package tui

import (
	"fmt"
	"image/color"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/cvt"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

type askLook struct {
	name          string
	width         int
	colorDisabled bool
}

func askLooks() []askLook {
	var looks []askLook
	for _, width := range []int{60, 100} {
		for _, off := range []bool{false, true} {
			looks = append(looks, askLook{name: fmt.Sprintf("width %d colour off %t", width, off), width: width, colorDisabled: off})
		}
	}
	return looks
}

func openAskLook(t *testing.T, data string, look askLook, height int) (model, chan requestAnswer) {
	t.Helper()
	m, answer := openQuestion(t, data)
	m.thread.id = "t1"
	m, _ = drive(t, m, tea.BackgroundColorMsg{Color: color.Black})
	if look.colorDisabled {
		m, _ = drive(t, m, tea.EnvMsg([]string{"NO_COLOR=1", "TERM=xterm-256color"}))
	}
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: look.width, Height: height})
	return armModel(m), answer
}

type askCell struct {
	row, col int
	style    uv.Style
}

type askFrame struct {
	t     *testing.T
	raw   string
	plain []string
	em    *cvt.Emulator
}

func readAskFrame(t *testing.T, m model) askFrame {
	t.Helper()
	raw := m.View().Content
	em := cvt.NewEmulator(m.screen.width, m.screen.height)
	if _, err := em.Write([]byte(strings.ReplaceAll(raw, "\n", "\r\n"))); err != nil {
		t.Fatal(err)
	}
	return askFrame{t: t, raw: raw, plain: strings.Split(ansi.Strip(raw), "\n"), em: em}
}

func (f askFrame) find(text string) askCell {
	f.t.Helper()
	for row, line := range f.plain {
		if before, _, ok := strings.Cut(line, text); ok {
			col := ansi.StringWidth(before)
			return askCell{row: row, col: col, style: f.em.CellAt(col, row).Style}
		}
	}
	f.t.Fatalf("frame lacks %q:\n%s", text, strings.Join(f.plain, "\n"))
	return askCell{}
}

func (f askFrame) words() string {
	var words []string
	for _, line := range f.plain {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "|")
		line = strings.TrimPrefix(line, "│")
		words = append(words, strings.Fields(line)...)
	}
	return strings.Join(words, " ")
}

func forEachAskLook(t *testing.T, check func(*testing.T, askLook)) {
	t.Helper()
	for _, look := range askLooks() {
		t.Run(look.name, func(t *testing.T) {
			t.Parallel()
			check(t, look)
		})
	}
}

func (f askFrame) requireNoColour(look askLook) {
	f.t.Helper()
	if look.colorDisabled && colourSGR(f.t, f.raw) {
		f.t.Fatalf("colour-off frame holds a colour sequence:\n%q", f.raw)
	}
}

func (f askFrame) requireDetailUnder(option, about string) (label, detail askCell) {
	f.t.Helper()
	label, detail = f.find(option), f.find(about)
	if detail.row != label.row+1 || detail.col != label.col {
		f.t.Fatalf("description of %s at %d:%d, label at %d:%d:\n%s", option, detail.row, detail.col, label.row, label.col, strings.Join(f.plain, "\n"))
	}
	return label, detail
}

type askDescription struct{ option, about, next string }

func requireDimmedDescription(t *testing.T, m model, look askLook, want askDescription) {
	t.Helper()
	frame := readAskFrame(t, m)
	label, detail := frame.requireDetailUnder(want.option, want.about)
	if following := frame.find(want.next); following.row <= detail.row {
		t.Fatalf("%q precedes the description of %s", want.next, want.option)
	}
	frame.requireNoColour(look)
	if !look.colorDisabled && detail.style.Fg == label.style.Fg {
		t.Fatalf("description of %s is not dimmed: %v", want.option, detail.style.Fg)
	}
}

func TestAskDescriptionSitsUnderItsFocusedOption(t *testing.T) {
	t.Parallel()
	forEachAskLook(t, func(t *testing.T, look askLook) {
		m, _ := openAskLook(t, askBatchInput(t), look, 24)
		requireDimmedDescription(t, m, look, askDescription{"Memory", "Clears on exit.", "2 (x) Disk"})
		requireDimmedDescription(t, askKeys(t, m, "down"), look, askDescription{"Disk", "Survives a restart.", "3 ( ) Other"})
	})
}

func askPanelSpan(f askFrame) int {
	return f.find("timeout").row - f.find("Draft").row
}

type askShortPanel struct{ height, filler int }

func askFourChoices(filler int) string {
	options := make([]string, 4)
	for i := range options {
		options[i] = fmt.Sprintf(`{"id":"o%[1]d","label":"Choice%[1]d","description":"About%[1]d %[2]s End%[1]d"}`, i+1, strings.Repeat("detail ", filler))
	}
	return strings.NewReplacer(`"input":"",`, "", `"isOther":false`, `"isOther":true`, `"options":null`, `"options":[`+strings.Join(options, ",")+`]`).Replace(askEditorInput("", ""))
}

func requireReachableDescriptions(t *testing.T, m model) {
	t.Helper()
	span := askPanelSpan(readAskFrame(t, m))
	for i := 1; i <= 4; i++ {
		frame := readAskFrame(t, m)
		frame.requireDetailUnder(fmt.Sprintf("Choice%d", i), fmt.Sprintf("About%d", i))
		frame.find(fmt.Sprintf("End%d", i))
		if got := askPanelSpan(frame); got != span {
			t.Fatalf("panel height changed from %d to %d", span, got)
		}
		m = askKeys(t, m, "down")
	}
}

func TestAskFocusedDescriptionStaysVisibleInAShortPanel(t *testing.T) {
	t.Parallel()
	for _, panel := range []askShortPanel{{height: 10}, {height: 12}, {height: 18, filler: 14}} {
		t.Run(fmt.Sprintf("height %d", panel.height), func(t *testing.T) {
			t.Parallel()
			forEachAskLook(t, func(t *testing.T, look askLook) {
				m, _ := openAskLook(t, askFourChoices(panel.filler), look, panel.height)
				requireReachableDescriptions(t, m)
			})
		})
	}
}

func requirePlainRefusal(t *testing.T, m model, field, want string) {
	t.Helper()
	m, _ = drive(t, m, correctionWarning("t1", "req-1", field))
	words := readAskFrame(t, m).words()
	assertContains(t, words, want)
	if strings.Contains(words, "answers.") || strings.Contains(words, "disallowed_control") {
		t.Fatalf("refusal shows the wire reason: %s", words)
	}
}

func TestAskRefusalNamesTheQuestionInPlainWords(t *testing.T) {
	t.Parallel()
	forEachAskLook(t, func(t *testing.T, look askLook) {
		m, answer := openAskLook(t, askBatchInput(t), look, 24)
		m = askKeys(t, m, "enter", "enter", "s", "enter")
		_ = answerJSON(t, answer)
		requirePlainRefusal(t, m, "answers.q2.text", "Remove the NUL character from this answer.")
		m, _ = drive(t, m, correctionWarning("t1", "req-1", "answers.q2.text"))
		frame := readAskFrame(t, m)
		frame.find("╭─ Retention")
		if strings.Contains(frame.words(), "Retention: ") {
			t.Fatalf("footer repeats the header: %s", frame.words())
		}
	})
}

func TestBasicQuestionRefusalNamesTheQuestionInPlainWords(t *testing.T) {
	t.Parallel()
	const data = `{"threadId":"t1","turnId":"turn-1","itemId":"i1","isBlocking":true,"questions":[{"id":"q1","header":"Reason","question":"Why?","isOther":false,"isSecret":false,"multiSelect":false,"options":null}]}`
	forEachAskLook(t, func(t *testing.T, look askLook) {
		m, answer := openAskLook(t, data, look, 24)
		m = submitTyped(t, typeText(t, m, "because"))
		_ = answerJSON(t, answer)
		m, _ = drive(t, m, correctionWarning("t1", "req-1", "answers.q1.answers[0]"))
		if want := "Answer not accepted. Reason: Remove the NUL character from this answer."; m.notice != want {
			t.Fatalf("notice %q, want %q", m.notice, want)
		}
		assertContains(t, readAskFrame(t, m).words(), "Answer not accepted. Reason:")
	})
}

type askSize struct{ width, height int }

func askRefusalWarning(field, reason string) notificationMsg {
	return newNotification("warning", []byte(`{"threadId":"t1","requestId":"req-1","message":"invalid text","reason":"`+reason+`","field":"`+field+`"}`))
}

func requireShortRefusal(t *testing.T, header string, size askSize) {
	t.Helper()
	data := strings.Replace(askBatchInput(t), "Storage", header, 1)
	m, answer := openAskLook(t, data, askLook{width: size.width}, 24)
	m = askKeys(t, m, "enter", "enter", "s", "enter")
	_ = answerJSON(t, answer)
	m, _ = drive(t, m, askRefusalWarning("answers.q1.note", "text_too_large"))
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: size.width, Height: size.height})
	words := readAskFrame(t, armModel(m)).words()
	first, _, _ := strings.Cut(header, " ")
	assertContains(t, words, first, "Shorten this note")
	if strings.Count(words, first) != 1 {
		t.Fatalf("footer repeats the header: %s", words)
	}
}

func TestAskShortRefusalKeepsTheInstructionOverTheHeader(t *testing.T) {
	t.Parallel()
	for _, header := range []string{"Storage", "Deployment target region name"} {
		for _, size := range []askSize{{60, 8}, {60, 9}, {40, 8}, {40, 9}} {
			t.Run(fmt.Sprintf("%s %dx%d", header, size.width, size.height), func(t *testing.T) {
				t.Parallel()
				requireShortRefusal(t, header, size)
			})
		}
	}
}

func TestAskShortRefusalOnATextQuestionKeepsItsFirstWords(t *testing.T) {
	t.Parallel()
	for _, height := range []int{8, 9} {
		t.Run(fmt.Sprintf("40x%d", height), func(t *testing.T) {
			t.Parallel()
			m, answer := openAskLook(t, askBatchInput(t), askLook{width: 40}, 24)
			m = askKeys(t, m, "enter", "enter", "s", "enter")
			_ = answerJSON(t, answer)
			m, _ = drive(t, m, askRefusalWarning("answers.q2.text", "text_too_large"))
			m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: height})
			assertContains(t, readAskFrame(t, armModel(m)).words(), "Shorten this")
		})
	}
}

func TestAskRefusalNamesTheNoteAtFault(t *testing.T) {
	t.Parallel()
	forEachAskLook(t, func(t *testing.T, look askLook) {
		m, answer := openAskLook(t, askBatchInput(t), look, 24)
		m = askKeys(t, m, "enter", "enter", "s", "enter")
		_ = answerJSON(t, answer)
		m, _ = drive(t, m, askRefusalWarning("answers.q1.note", "text_too_large"))
		assertContains(t, readAskFrame(t, m).words(), "Shorten this note to 2000 characters or fewer.")
	})
}

func TestAskRefusedEditUsesPlainWords(t *testing.T) {
	t.Parallel()
	forEachAskLook(t, func(t *testing.T, look askLook) {
		m, _ := openAskLook(t, askBatchInput(t), look, 24)
		m = askKeys(t, m, "n")
		long, _ := drive(t, m, tea.PasteMsg{Content: strings.Repeat("x", 2001)})
		assertContains(t, readAskFrame(t, long).words(), "Shorten this note to 2000 characters or fewer.")
		m, _ = drive(t, m, tea.PasteMsg{Content: "\x00"})
		words := readAskFrame(t, m).words()
		assertContains(t, words, "Remove the NUL character from this note.")
		if strings.Contains(words, "disallowed_control") || strings.Contains(words, "Edit refused") {
			t.Fatalf("edit refusal shows the reason code: %s", words)
		}
	})
}

func requireIndentedAnswer(t *testing.T, f askFrame, header, answer string) {
	t.Helper()
	name := f.find(header + " · ")
	below := f.plain[name.row+1]
	before, _, ok := strings.Cut(below, answer)
	col := ansi.StringWidth(before)
	if !ok || col <= name.col {
		t.Fatalf("answer %q is not indented under %q:\n%s", answer, header, strings.Join(f.plain, "\n"))
	}
	weight := f.em.CellAt(col, name.row+1).Style.Attrs
	if name.style.Attrs&uv.AttrBold == 0 || weight&uv.AttrBold != 0 {
		t.Fatalf("weight does not separate %q (%b) from %q (%b)", header, name.style.Attrs, answer, weight)
	}
}

func TestAskReviewSetsAnswersApartFromNames(t *testing.T) {
	t.Parallel()
	forEachAskLook(t, func(t *testing.T, look askLook) {
		m, _ := openAskLook(t, askBatchInput(t), look, 24)
		frame := readAskFrame(t, askKeys(t, m, "enter", "enter", "s"))
		requireIndentedAnswer(t, frame, "Storage", "Disk")
		requireIndentedAnswer(t, frame, "Retention", "7")
		frame.requireNoColour(look)
	})
}

type askOffer struct {
	data, want string
	absent     []string
}

func requireTimeoutLine(t *testing.T, look askLook, offer askOffer) {
	t.Helper()
	m, _ := openAskLook(t, offer.data, look, 24)
	words := readAskFrame(t, m).words()
	assertContains(t, words, offer.want)
	for _, absent := range offer.absent {
		if strings.Contains(words, absent) {
			t.Fatalf("frame claims %q:\n%s", absent, words)
		}
	}
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: look.width, Height: 6})
	assertContains(t, liveRowText(m), offer.want)
}

func TestAskTimeoutLineWithoutRecommendations(t *testing.T) {
	t.Parallel()
	offer := askOffer{askEditorInput("text", ""), "No choice is made at timeout", []string{"Recommendations apply"}}
	forEachAskLook(t, func(t *testing.T, look askLook) { requireTimeoutLine(t, look, offer) })
}

func TestAskTimeoutLineWithEveryRecommendation(t *testing.T) {
	t.Parallel()
	data := strings.Replace(askEditorInput("text", ""), `"default":{},`, `"default":{"text":"notes"},`, 1)
	offer := askOffer{data, "Recommendations apply at timeout", []string{"Only", "No choice"}}
	forEachAskLook(t, func(t *testing.T, look askLook) { requireTimeoutLine(t, look, offer) })
}

func TestAskTimeoutLineWithSomeRecommendations(t *testing.T) {
	t.Parallel()
	offer := askOffer{askBatchInput(t), "Only recommendations apply at timeout", []string{"No choice"}}
	forEachAskLook(t, func(t *testing.T, look askLook) { requireTimeoutLine(t, look, offer) })
}

func TestAskPartialTimeoutLineStaysDistinctAt44Columns(t *testing.T) {
	t.Parallel()
	look := askLook{width: 44}
	requireTimeoutLine(t, look, askOffer{askBatchInput(t), "Only recommendations apply at timeout", nil})
	data := strings.Replace(askEditorInput("text", ""), `"default":{},`, `"default":{"text":"notes"},`, 1)
	requireTimeoutLine(t, look, askOffer{data, "Recommendations apply at timeout", []string{"Only"}})
}
