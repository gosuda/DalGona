package messages

import (
	"strconv"
	"strings"
)

func ComposerUnknownCommand(query string) string {
	return strings.Replace("No command named /{query}. Start with // to send a message that begins with /.", "{query}", query, 1)
}

func ComposerThreadOpening(endpoint string) string {
	return strings.Replace("The thread is still opening on {endpoint}; wait for it to load.", "{endpoint}", endpoint, 1)
}

func ComposerThreadMissing(endpoint string) string {
	return strings.Replace("This thread no longer exists on {endpoint}; open another thread.", "{endpoint}", endpoint, 1)
}

func ComposerSandboxSet(mode string) string {
	return strings.Replace("Sandbox set to {mode} for this thread", "{mode}", mode, 1)
}

func ComposerUnknownSandbox(mode string) string {
	return strings.Replace("Unknown sandbox mode {mode}; use read-only, workspace-write, or off", "{mode}", mode, 1)
}

func ComposerUnknownRecipe(target, usage string) string {
	return strings.NewReplacer("{target}", strconv.Quote(target), "{usage}", usage).Replace("Unknown recipe {target}. {usage}")
}

func ComposerRecipeStarted(target string) string {
	return strings.Replace("Started recipe {target}", "{target}", target, 1)
}

func CommandPaletteShortcut(hint string) string {
	return strings.Replace("Command palette ({hint})", "{hint}", hint, 1)
}

func CommandConnectEndpoint(endpoint string) string {
	return strings.Replace("Connect {endpoint}", "{endpoint}", endpoint, 1)
}

func CommandThreadDidNotOpen(title string) string {
	return strings.Replace("{title} did not open", "{title}", title, 1)
}
