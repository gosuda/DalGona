package tui

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

const askStoreChoice = `{"threadId":"t1","turnId":"turn-1","itemId":"store","isBlocking":true,"expiresAt":300000,"serverTime":1000,"questions":[{"id":"q1","header":"Store","question":"Which store?","isOther":true,"isSecret":false,"multiSelect":false,"default":{},"options":[{"id":"o1","label":"SQLite","description":"One file"},{"id":"o2","label":"Postgres","description":"A server"}]}]}`

func TestStructuredQuestionQuestionMarkOpensKeysWithoutActionsHint(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, data, shown string
		keys              []string
	}{
		{name: "choice", data: askStoreChoice, shown: "p preview"},
		{name: "boolean", data: askVerdicts, shown: "y yes"},
		{name: "free text", data: askEditorInput("text", ""), shown: "e edit", keys: []string{"esc"}},
		{name: "review", data: askVerdicts, shown: "Esc Back", keys: []string{"y", "y"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			now := time.Unix(2_000_000_000, 0)
			m := kdModel(t, &now, 200, 40)
			answer := make(chan requestAnswer, 1)
			m, _ = drive(t, m, questionRequest(answer, tc.data))
			now = now.Add(decisionArmWindow)
			m = askKeys(t, m, tc.keys...)
			kdHas(t, m, tc.shown)
			kdLacks(t, m, "? Actions", "Enter advance")

			m = kdPress(t, m, press('?', 0, "?"))
			kdHas(t, m, "Keys")
			kdGroupShown(t, m, "Questions")
			kdLacks(t, m, "Enter advance")
			m = kdPress(t, m, press(tea.KeyEscape, 0, ""))
			now = now.Add(decisionArmWindow)
			kdHas(t, m, tc.shown)
			kdNoAnswer(t, answer, "? changed or submitted the structured question")
		})
	}
}
