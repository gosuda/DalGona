package main

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/scripthost"
)

const dalRunUsage = "usage: dal run <boost|teamwork|swarm|path.star> [prompt] [--arg k=v ...]"

type dalRunInvocation struct {
	target string
	prompt string
	args   jsontext.Value
}

var dalRunWorker scripthost.WorkerFunc

func runRecipe(ctx context.Context, home string, args []string, stdout, stderr io.Writer) int {
	inv, err := parseDalRunInvocation(args)
	if err != nil {
		if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
			fmt.Fprintf(stderr, "%s: %v\n", binary, err)
		}
		fmt.Fprintln(stderr, dalRunUsage)
		return 2
	}
	plan, err := compileDalRecipe(inv)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", binary, err)
		return 1
	}
	res, err := executeDalRecipe(ctx, home, plan, inv.args)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", binary, err)
		return 1
	}
	if err := writeDalRunOutput(stdout, res.Final); err != nil {
		fmt.Fprintf(stderr, "%s: recipe completed, failed to write output: %v (incomplete delivery)\n", binary, err)
		return 1
	}
	return 0
}

func writeDalRunOutput(stdout io.Writer, final string) error {
	if final == "" {
		return nil
	}
	sigpipe := make(chan os.Signal, 1)
	signal.Notify(sigpipe, syscall.SIGPIPE)
	defer signal.Stop(sigpipe)
	write := func(text string) error {
		n, err := io.WriteString(stdout, text)
		if err == nil && n != len(text) {
			return io.ErrShortWrite
		}
		return err
	}
	if err := write(final); err != nil || strings.HasSuffix(final, "\n") {
		return err
	}
	return write("\n")
}

func parseDalRunInvocation(args []string) (dalRunInvocation, error) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return dalRunInvocation{}, errors.New("recipe or .star file is required")
	}
	var pairs []string
	var promptParts []string
	for i := 1; i < len(args); i++ {
		if args[i] == "--arg" {
			if i+1 == len(args) {
				return dalRunInvocation{}, errors.New("--arg requires k=v")
			}
			pairs = append(pairs, args[i+1])
			i++
			continue
		}
		if strings.HasPrefix(args[i], "-") {
			return dalRunInvocation{}, fmt.Errorf("unexpected argument %q; pass each value as --arg k=v", args[i])
		}
		promptParts = append(promptParts, args[i])
	}
	encoded, err := encodeDalRunArgs(pairs)
	if err != nil {
		return dalRunInvocation{}, err
	}
	return dalRunInvocation{
		target: args[0],
		prompt: strings.Join(promptParts, " "),
		args:   encoded,
	}, nil
}

func encodeDalRunArgs(pairs []string) (jsontext.Value, error) {
	if len(pairs) == 0 {
		return nil, nil
	}
	var out bytes.Buffer
	encoder := jsontext.NewEncoder(&out)
	if err := encoder.WriteToken(jsontext.BeginObject); err != nil {
		return nil, fmt.Errorf("encode run args: %w", err)
	}
	for _, pair := range pairs {
		if err := writeDalArg(encoder, pair); err != nil {
			return nil, err
		}
	}
	if err := encoder.WriteToken(jsontext.EndObject); err != nil {
		return nil, fmt.Errorf("encode run args: %w", err)
	}
	return jsontext.Value(bytes.TrimSpace(out.Bytes())), nil
}

func writeDalArg(encoder *jsontext.Encoder, pair string) error {
	key, value, ok := strings.Cut(pair, "=")
	if !ok || key == "" {
		return fmt.Errorf("--arg %q is not k=v", pair)
	}
	if err := encoder.WriteToken(jsontext.String(key)); err != nil {
		return fmt.Errorf("encode run arg %s: %w", key, err)
	}
	raw := jsontext.Value(value)
	if raw.IsValid() {
		return encoder.WriteValue(raw)
	}
	return encoder.WriteToken(jsontext.String(value))
}

func compileDalRecipe(inv dalRunInvocation) (scripthost.CompiledPlan, error) {
	var extra map[string]any
	if len(inv.args) > 0 {
		if err := json.Unmarshal(inv.args, &extra); err != nil {
			return scripthost.CompiledPlan{}, fmt.Errorf("invalid run args: %w", err)
		}
	}
	input := scripthost.CompileInput{
		Goal:      strings.TrimSpace(inv.prompt),
		ExtraArgs: extra,
	}
	if !strings.HasSuffix(inv.target, ".star") {
		if slices.Contains(scripthost.BuiltinRecipes(), inv.target) {
			input.Recipe = inv.target
			return scripthost.Compile(input)
		}
		return scripthost.CompiledPlan{}, fmt.Errorf("unknown recipe %q: expected boost, teamwork, swarm, or a .star file", inv.target)
	}
	src, err := os.ReadFile(inv.target)
	if err != nil {
		return scripthost.CompiledPlan{}, fmt.Errorf("cannot read recipe: %w; check the path and file permissions", err)
	}
	if len(bytes.TrimSpace(src)) == 0 {
		return scripthost.CompiledPlan{}, fmt.Errorf("recipe file %q is empty", inv.target)
	}
	input.Recipe = strings.TrimSuffix(filepath.Base(inv.target), ".star")
	input.Source = src
	input.ExplicitSource = true
	return scripthost.Compile(input)
}

func executeDalRecipe(ctx context.Context, home string, plan scripthost.CompiledPlan, rawArgs jsontext.Value) (res scripthost.RunResult, err error) {
	local, err := startHost(ctx, home, config.Flags{})
	if err != nil {
		return scripthost.RunResult{}, err
	}
	defer func() { err = errors.Join(err, local.close()) }()
	cwd, err := os.Getwd()
	if err != nil {
		return scripthost.RunResult{}, err
	}
	thread, err := local.host.Start(ctx, agent.ThreadSpec{Cwd: cwd})
	if err != nil {
		return scripthost.RunResult{}, err
	}
	defer func() { err = errors.Join(err, thread.Close()) }()
	cfg := scripthost.Config{Logger: local.log}
	spec := scripthost.RunSpec{RepoDir: cwd, Args: rawArgs, Worker: dalRunWorker}
	return scripthost.Run(ctx, thread, cfg, plan, spec)
}
