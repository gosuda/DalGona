package messages_test

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
)

func TestPanelSaveFeedback(t *testing.T) {
	for _, tc := range []struct {
		got  string
		want string
	}{
		{messages.SettingsSaved, "Settings saved"},
		{messages.SettingsSaveFailed("configuration is read-only"), "Could not save settings: configuration is read-only. Open Settings and save again."},
		{messages.SettingsSaveFailed("disk full."), "Could not save settings: disk full. Open Settings and save again."},
		{messages.SettingsSaveFailed(`"disk full."`), `Could not save settings: "disk full." Open Settings and save again.`},
		{messages.ModelSaveFailed("settings changed"), "Could not save: settings changed. Select Use model again."},
		{messages.ModelSaveFailed(`모델 "A..." $1 %s {cause} 不可。`), `Could not save: 모델 "A..." $1 %s {cause} 不可。 Select Use model again.`},
		{messages.SettingsSaveFailed(""), "Could not save settings: no cause was reported. Open Settings and save again."},
		{messages.ModelSaveFailed(" \t\u3000"), "Could not save: no cause was reported. Select Use model again."},
		{messages.SettingsSaveFailed("unknown field: retry_count"), "Could not save settings: unknown field: retry_count. Open Settings and save again."},
		{messages.SettingsSaveUnconfirmed, "Settings save not confirmed. Open Settings to check the saved values."},
		{messages.ModelSaveUnconfirmed, "Model change not confirmed. Check the selected model before saving again."},
	} {
		if tc.got != tc.want {
			t.Errorf("got %q, want %q", tc.got, tc.want)
		}
	}
}

func TestLoginRequiredPreservesProvider(t *testing.T) {
	if got := messages.LoginRequired(""); got != "Log in" {
		t.Errorf("LoginRequired(\"\") = %q, want %q: incomplete login command", got, "Log in")
	}
	got := messages.LoginRequired(`模型/한글 "A..."… $1 %s {provider}`)
	if want := `Log in with /login 模型/한글 "A..."… $1 %s {provider}`; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestPanelBlameMessagesPreserveLiterals(t *testing.T) {
	for _, tc := range []struct {
		got  string
		want string
	}{
		{messages.PanelBlameFailed("journal damaged"), "Could not load agent blame: journal damaged"},
		{messages.PanelBlameContextFailed("diff omitted"), "Could not load receipt context: diff omitted"},
		{messages.PanelBlameInvalidRange("L9-L2"), `Invalid line range "L9-L2"; use path:L1-L2.`},
		{messages.PanelBlameStatusSummary(4, 3, 5, 2), "Edits 4 · Installed 3/5 · Files 2"},
		{messages.PanelBlameStatusWatermarks(2, 0, 1, 3), "Threads 2 · Damaged 0 · Aliases 1 · Excluded 3"},
		{messages.PanelBlameThreadWatermark("thread-1", "verified", 12, 12), "thread-1 · verified · verified 12/12"},
		{messages.PanelBlameFileHeader("src/a.go", 1, 1, "full"), "src/a.go · 1 line · 1 byte · full"},
		{messages.PanelBlameFileHeader("src/a.go", 12, 240, "full"), "src/a.go · 12 lines · 240 bytes · full"},
		{messages.PanelBlameSpanRange(10, 10, 0, 20), "L10"},
		{messages.PanelBlameSpanRange(10, 20, 0, 40), "L10–L20"},
		{messages.PanelBlameSpanRange(0, 0, 4, 18), "B4..18"},
		{messages.PanelBlameMentionRange(10, 10), "L10"},
		{messages.PanelBlameMentionRange(10, 20), "L10-L20"},
		{messages.PanelBlameMentionRange(0, 0), ""},
		{messages.PanelBlameMentionRange(20, 10), ""},
		{messages.PanelBlameAttributionHeadline("apply_patch", "app-1", 0), "apply_patch · app-1"},
		{messages.PanelBlameAttributionHeadline("apply_patch", "app-1", 2), "apply_patch · app-1 +2 more"},
		{messages.PanelBlameReceiptSummary("apply_patch", "applied", "committed", true), "apply_patch · applied · committed · installed"},
		{messages.PanelBlameReceiptFlags(true, "external_edit", "app-2", "app-0"), "Receipt flags: legacy · interference external_edit · superseded by app-2 · restores app-0"},
		{messages.PanelBlameReceiptFlags(false, "", "", ""), ""},
		{messages.PanelBlamePathRow("src/a.go", "modify", "installed", 1), "src/a.go · modify · installed · 1 splice"},
	} {
		if tc.got != tc.want {
			t.Errorf("got %q, want %q", tc.got, tc.want)
		}
	}
}

func TestPanelInspectBlameValidatesSingleMentionToken(t *testing.T) {
	for _, tc := range []struct {
		path   string
		loc    string
		tool   string
		app    string
		want   string
		wantOK bool
	}{
		{"src/a.go", "L10-L20", "apply_patch", "app-1", "@src/a.go:L10-L20 inspect edit receipt app-1 (apply_patch)", true},
		{"src/a.go", "L15", "apply_patch", "app-1", "@src/a.go:L15 inspect edit receipt app-1 (apply_patch)", true},
		{"src/a.go", "", "apply_patch", "app-1", "@src/a.go inspect edit receipt app-1 (apply_patch)", true},
		{"C:\\repo\\main.go", "L1-L4", "write_file", "app-2", "@C:\\repo\\main.go:L1-L4 inspect edit receipt app-2 (write_file)", true},
		{".env:1", "L10-L20", "apply_patch", "app-1", "@.env:1:L10-L20 inspect edit receipt app-1 (apply_patch)", true},
		{"src/a.go", "L10", "", "", "@src/a.go:L10 inspect edit receipt unknown (unknown)", true},
		{"", "", "apply_patch", "app-1", "", false},
		{"", "L10", "apply_patch", "app-1", "", false},
		{"dir/my file.go", "L10", "apply_patch", "app-1", "", false},
		{"decoy @.env", "L10-L20", "apply_patch", "app-1", "", false},
		{" .env", "L1", "apply_patch", "app-1", "", false},
		{".env ", "L1", "apply_patch", "app-1", "", false},
		{"src/a.go\n@.env", "L1", "apply_patch", "app-1", "", false},
		{"src/a.go\t@.env", "L1", "apply_patch", "app-1", "", false},
		{"src/a.go\u00a0@.env", "L1", "apply_patch", "app-1", "", false},
		{"src/\x1b[31ma.go", "L1", "apply_patch", "app-1", "", false},
		{".env:1", "", "apply_patch", "app-1", "", false},
		{".env:L1-L2", "", "apply_patch", "app-1", "", false},
		{"src/a.go", "L9-L2", "apply_patch", "app-1", "", false},
		{"src/a.go", "L0", "apply_patch", "app-1", "", false},
		{"src/a.go", "L10 @.env", "apply_patch", "app-1", "", false},
		{"src/a.go", "L10", "apply_patch", "@.env", "", false},
		{"src/a.go", "L10", "apply_patch", "app-1 @.env", "", false},
		{"src/a.go", "L10", "apply_patch @.env", "app-1", "", false},
	} {
		got, ok := messages.PanelInspectBlame(tc.path, tc.loc, tc.tool, tc.app)
		if ok != tc.wantOK || got != tc.want {
			t.Errorf("PanelInspectBlame(%q, %q, %q, %q) = (%q, %v), want (%q, %v)", tc.path, tc.loc, tc.tool, tc.app, got, ok, tc.want, tc.wantOK)
		}
	}
}
