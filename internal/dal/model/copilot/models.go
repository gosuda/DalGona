package copilot

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	json "encoding/json/v2"

	model "github.com/gosuda/dalgona/llm"
)

const maxCatalogBytes = 4 << 20

type catalog struct {
	Data []catalogEntry `json:"data"`
}

type catalogEntry struct {
	ID            string `json:"id"`
	PickerEnabled bool   `json:"model_picker_enabled"`
	Capabilities  struct {
		Limits struct {
			MaxContext int `json:"max_context_window_tokens"`
			MaxOutput  int `json:"max_output_tokens"`
		} `json:"limits"`
		Supports struct {
			ReasoningEffort jsontext.Value `json:"reasoning_effort"`
		} `json:"supports"`
	} `json:"capabilities"`
}

type listing struct {
	token  string
	status int
	body   []byte
}

func (p *Provider) Models(ctx context.Context) ([]model.Model, error) {
	ctx, renew := p.tokens.reauthorizing(nil)(ctx)
	reply, err := p.fetchListing(ctx)
	if err == nil && reply.status == http.StatusUnauthorized && renew(ctx) {
		reply, err = p.fetchListing(ctx)
	}
	if err != nil {
		return nil, err
	}
	if len(reply.body) > maxCatalogBytes {
		return nil, errors.New("copilot: models response exceeds 4 MiB")
	}
	if reply.status < http.StatusOK || reply.status >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("copilot: models request returned HTTP %d%s", reply.status, providerDetail(reply.body, reply.token))
	}
	return decodeModels(reply.body, p.windows)
}

func (p *Provider) fetchListing(ctx context.Context) (listing, error) {
	token, err := p.tokens.bearer(ctx)
	if err != nil {
		return listing{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(p.baseURL, "/")+"/models", nil)
	if err != nil {
		return listing{}, fmt.Errorf("copilot: create models request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return listing{}, fmt.Errorf("copilot: models request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCatalogBytes+1))
	if err != nil {
		return listing{}, fmt.Errorf("copilot: read models response: %w", err)
	}
	return listing{token: token, status: resp.StatusCode, body: body}, nil
}

func decodeModels(body []byte, windows map[string]int) ([]model.Model, error) {
	var payload catalog
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("copilot: decode models: %w", err)
	}
	models := make([]model.Model, 0, len(payload.Data))
	seen := make(map[string]struct{}, len(payload.Data))
	for _, entry := range payload.Data {
		if _, repeated := seen[entry.ID]; repeated || !entry.PickerEnabled {
			continue
		}
		seen[entry.ID] = struct{}{}
		limits := entry.Capabilities.Limits
		models = append(models, model.Model{
			ID:         entry.ID,
			Context:    model.ContextWindow(entry.ID, limits.MaxContext, windows),
			MaxOutput:  limits.MaxOutput,
			Efforts:    efforts(entry.Capabilities.Supports.ReasoningEffort),
			ToolChoice: true,
		})
	}
	return models, nil
}

func efforts(raw jsontext.Value) []string {
	var levels []string
	if err := json.Unmarshal(raw, &levels); err != nil {
		return nil
	}
	var kept []string
	for _, level := range levels {
		level = strings.ToLower(strings.TrimSpace(level))
		if level != "" && !slices.Contains(kept, level) {
			kept = append(kept, level)
		}
	}
	return kept
}
