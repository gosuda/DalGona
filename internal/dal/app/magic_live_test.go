package app

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestMagicEditUsesLiveSmolRole(t *testing.T) {
	h := newMagicHost(t, "local/old-small")
	completer := newMagicCompleter(h.cfg, h.creds, h.roles)
	if err := h.host.WriteSettings(config.SettingEdit{Key: "roles.smol", Value: "local/new-small"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.runMagic(t, completer, "local/working-model"); err != nil {
		t.Fatal(err)
	}
	models, _ := h.recorder.seen()
	if len(models) != 2 || models[0] != "new-small" || models[1] != "new-small" {
		t.Fatalf("apply models = %v, want new-small twice", models)
	}
}
