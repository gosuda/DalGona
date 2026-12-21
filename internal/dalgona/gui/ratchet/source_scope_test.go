package ratchet

import (
	"slices"
	"strconv"
	"testing"
	"testing/fstest"
)

func TestLocalControlsCannotTradeAllowances(t *testing.T) {
	const file = "panel/window.go"
	before := scanFragment(t, file, `func draw(){ var open widget.Clickable; _ = open }`)
	for _, decl := range []string{
		`func draw(){ var other widget.Clickable; _ = other }`,
		`func draw(){ var open, extra widget.Clickable; _, _ = open, extra }`,
	} {
		if compareInventory(before, scanFragment(t, file, decl)) == nil {
			t.Errorf("reused another control’s allowance: %s", decl)
		}
	}
}

func TestInventoryFollowsPackageDeclarationsAcrossFiles(t *testing.T) {
	for _, names := range [][2]string{{"a.go", "b.go"}, {"b.go", "a.go"}} {
		files := fstest.MapFS{
			"shell/" + names[0]: {Data: []byte(`package shell; import ink "image/color"; type Shade = ink.NRGBA; const failed = "Failed: "`)},
			"shell/" + names[1]: {Data: []byte(`package shell; var background = Shade{A:255}; func warn(name string) string { return failed + name }`)},
			"panel/other.go":    {Data: []byte(`package panel; const failed = "id-"; func key(name string) string {return failed + name}`)},
		}
		rows, err := inventory(files)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 2 || compareInventory(nil, rows) == nil {
			t.Errorf("%v: missing color or prose, or leaked declarations: %v", names, rows)
		}
	}
}

func TestSentenceBindingsRespectBlockAndParameterScope(t *testing.T) {
	for _, tc := range []struct {
		body string
		want int
	}{
		{`const p = "Failed: "; func key(name string) { for p := range map[string]int{} { _ = p + name } }`, 0},
		{`const (a = "Failed: "; b); func label(name string) string { return b + name }`, 1},
		{`var p = "id-"; func label(name string) string { { p = "Failed: " }; return p + name }`, 1},
		{`func label(name string) string { p := "Failed: "; { p := "id-"; _ = p + name }; return p + name }`, 1},
		{`func label(name string) string { p := "id-"; { p := "Failed: "; _ = p + name }; return p + name }`, 1},
		{`const p = "Failed: "; func key(p, name string) string { return p + name }`, 0},
		{`func key(name string) string { p := "Failed: "; _ = p; f := func(p string) string {return p + name}; return f("id-") }`, 0},
		{`func label(name string) string { var p = "Failed: "; return p + name }; func key(p,name string) string { return p + name }`, 1},
	} {
		if rows := scanFragment(t, "shell/text.go", tc.body); len(rows) != tc.want {
			t.Errorf("%s: expected %d assembled sentences, got %v", tc.body, tc.want, rows)
		}
	}
}

func TestJoinedSentencesUseOnlyTheMatchingBuilder(t *testing.T) {
	for _, tc := range []struct {
		body string
		want int
	}{
		{`return str.Join([]string{"Waiting for ", name}, "")`, 1},
		{`return str.Join([]string{"Waiting", "for", name}, " ")`, 1},
		{`return str.Join([]string{"Open", "settings"}, " ")`, 0},
		{`b := new(str.Builder); b.WriteString("Waiting for "); b.WriteString(name); return b.String()`, 1},
		{`b := &str.Builder{}; b.WriteString("Waiting for "); b.WriteString(name); return b.String()`, 1},
		{`parts := []string{"Waiting for ", name}; return str.Join(parts, "")`, 1},
		{`names := namesFor(name); return str.Join(names, " are waiting for ")`, 1},
		{`var b str.Builder; b.WriteString("Waiting for "); b.WriteString(name); return b.String()`, 1},
		{`var b str.Builder; b.WriteString(name); b.WriteString(" is waiting"); return b.String()`, 1},
		{`var b str.Builder; b.WriteString("Waiting for "); b.Reset(); b.WriteString(name); return b.String()`, 0},
		{`var b, c str.Builder; b.WriteString("Waiting for "); c.WriteString(name); return c.String()`, 0},
	} {
		src := `package shell; import str "strings"; func label(name string) string { ` + tc.body + ` }`
		rows, err := scanFile("shell/text.go", []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != tc.want {
			t.Errorf("%s: expected %d assembled sentences, got %v", tc.body, tc.want, rows)
		}
	}
}

func TestFormattedBuilderProseCountsOnlyForTrackedBuilders(t *testing.T) {
	for _, tc := range []struct {
		body string
		want int
	}{
		{`var b str.Builder; fmt.Fprintf(&b, "Waiting for %s\n", name); return b.String()`, 1},
		{`var checks str.Builder; fmt.Fprintf(&checks, "Build %02d: verify release notes and install steps.\n", i+1); return checks.String()`, 1},
		{`b := &str.Builder{}; fmt.Fprintf(b, "Waiting for %s", name); return b.String()`, 1},
		{`b := new(str.Builder); fmt.Fprintf(b, "Waiting for %s", name); return b.String()`, 1},
		{`var b str.Builder; fmt.Fprint(&b, "Waiting for ", name); return b.String()`, 1},
		{`var b str.Builder; fmt.Fprintln(&b, "Waiting for", name); return b.String()`, 1},
		{`var b str.Builder; b.WriteString("Waiting for "); fmt.Fprintf(&b, "%s today", name); return b.String()`, 1},
		{`var b str.Builder; fmt.Fprintf(&b, "%s", name); b.WriteString(" is waiting"); return b.String()`, 1},
		{`var b str.Builder; fmt.Fprintf(&b, "%s", fmt.Sprintf("Waiting for %s", name)); return b.String()`, 1},
		{`var b str.Builder; fmt.Fprintf(&b, "%s", fmt.Sprintf("Open %s\n", name)); fmt.Fprintf(&b, "Retry %s\n", name); return b.String()`, 2},
		{`var b str.Builder; fmt.Fprintf(&b, "%s", fmt.Sprintf("Open %s\nRetry %s\n", name, name)); return b.String()`, 2},
		{`var b str.Builder; fmt.Fprintf(&b, "%s", fmt.Sprintf("op:%s\n", name)); fmt.Fprintf(&b, "Retry %s\n", name); return b.String()`, 1},
		{`var b str.Builder; fmt.Fprintf(&b, "%s", fmt.Sprintf("q%d:%s\n", i+1, name)); fmt.Fprintf(&b, "Retry %s\n", name); return b.String()`, 1},
		{`var b str.Builder; fmt.Fprintf(&b, "%s", fmt.Sprintf("org.example.%s\n", name)); return b.String()`, 0},
		{`var b str.Builder; b.WriteString(fmt.Sprintf("Open %s\n", name)); return b.String()`, 1},
		{`var b str.Builder; w := &b; fmt.Fprintf(w, "Waiting for %s", name); return b.String()`, 1},
		{`b := &str.Builder{}; w := b; fmt.Fprintf(w, "Waiting for %s", name); return b.String()`, 1},
		{`var b str.Builder; w := &b; w.WriteString("Waiting for "); w.WriteString(name); return b.String()`, 1},
		{`var b, c str.Builder; fmt.Fprintf(&b, "Waiting for %s", name); fmt.Fprintf(&c, "Waiting for %s", name); return name`, 2},
		{`var b str.Builder; fmt.Fprintf(&b, "Waiting for %s", name); b.Reset(); fmt.Fprintf(&b, "Open settings for %s", name); return b.String()`, 2},
		{`var b str.Builder; fmt.Fprintf(&b, "q%d:%s\n", i+1, name); return b.String()`, 0},
		{`var b str.Builder; fmt.Fprintf(&b, "org.example.%s", name); return b.String()`, 0},
		{`var b str.Builder; fmt.Fprintf(&b, "op:%s", name); return b.String()`, 0},
		{`var b str.Builder; fmt.Fprintf(&b, "op:%s\n", name); return b.String()`, 0},
		{`var b str.Builder; fmt.Fprintf(&b, "org.example.%s\r\n", name); return b.String()`, 0},
		{`var b str.Builder; fmt.Fprintf(&b, "Open settings\n%s\n", name); return b.String()`, 0},
		{`var b str.Builder; fmt.Fprintf(&b, "Open %s\nRetry %s\n", name, name); return b.String()`, 2},
		{`var b str.Builder; fmt.Fprint(&b, "Open ", name); b.WriteByte('\n'); fmt.Fprint(&b, "Open ", name); return b.String()`, 2},
		{`var b str.Builder; fmt.Fprint(&b, "Open ", name); b.WriteRune('\n'); fmt.Fprint(&b, "Open ", name); return b.String()`, 2},
		{`var b *str.Builder = new(str.Builder); w := b; fmt.Fprintf(w, "Waiting for %s", name); return b.String()`, 1},
		{`var b *str.Builder = &str.Builder{}; w := b; fmt.Fprintf(w, "Waiting for %s", name); return b.String()`, 1},
		{`var b str.Builder; fmt.Fprintf(&b, "Waiting for home\n"); return b.String()`, 0},
		{`var buf bytes.Buffer; fmt.Fprintf(&buf, "Waiting for %s", name); return buf.String()`, 0},
		{`fmt.Fprintf(os.Stderr, "diagnostic failed: %v\n", name); return name`, 0},
		{`var b, c str.Builder; b.WriteString("Waiting for "); fmt.Fprintf(&c, "%s", name); return b.String()`, 0},
		{`var b str.Builder; b.WriteString("Waiting for "); b.Reset(); fmt.Fprintf(&b, "%s", name); return b.String()`, 0},
		{`var b str.Builder; fmt.Fprint(&b, "q", i); return b.String()`, 0},
		{`var b str.Builder; b.WriteString("direction: right\n"); fmt.Fprintf(&b, "%s: %s\n", name, name); return b.String()`, 0},
		{`var b str.Builder; fmt.Fprintf(&b, "First line %s\n", name); fmt.Fprintf(&b, "Second line %s\n", name); return b.String()`, 2},
		{`var b str.Builder; c := b; b.WriteString("Waiting for "); fmt.Fprint(&c, name); return c.String()`, 0},
		{`var b str.Builder; fmt.Fprintln(&b, "Open", name); return b.String()`, 1},
	} {
		src := `package shell; import ("bytes"; "fmt"; "os"; str "strings"); func label(name string, i int) string { ` + tc.body + ` }`
		rows, err := scanFile("shell/text.go", []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != tc.want {
			t.Errorf("%s: expected %d assembled sentences, got %v", tc.body, tc.want, rows)
		}
	}
	for _, tc := range []struct {
		src  string
		want int
	}{
		{`package shell; import f "fmt"; import str "strings"; func label(name string) string { var b str.Builder; f.Fprintf(&b, "Waiting for %s", name); return b.String() }`, 1},
		{`package shell; import . "fmt"; import str "strings"; func label(name string) string { var b str.Builder; Fprintf(&b, "Waiting for %s", name); return b.String() }`, 1},
		{`package shell; import "fmt"; import str "strings"; func label(b *str.Builder, name string) string { fmt.Fprintf(b, "Waiting for %s", name); return b.String() }`, 0},
		{`package shell; import ("fmt"; "io"); func label(w io.Writer, name string) string { fmt.Fprintf(w, "Waiting for %s", name); return name }`, 0},
		{`package shell; import "fmt"; import str "strings"; func label(fmt string) string { var b str.Builder; fmt.Fprintf(&b, "Waiting for %s", fmt); return b.String() }`, 0},
	} {
		rows, err := scanFile("shell/text.go", []byte(tc.src))
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != tc.want {
			t.Errorf("%s: expected %d assembled sentences, got %v", tc.src, tc.want, rows)
		}
	}
}

func TestStaticLabelAndQualifiedMemberRemainNonDynamic(t *testing.T) {
	files := fstest.MapFS{
		"view/labels.go": {Data: []byte(`package view; const name = "Start thread"; const service = "org.example.Cache"`)},
		"view/draw.go": {Data: []byte(`package view
import "strings"
func title() string { return "+ " + name }
func event(member string) string { return service + "." + member }
func text() string { var out strings.Builder; out.WriteString("Show "); out.WriteString(name); return out.String() }`)},
	}
	rows, err := inventory(files)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("reported static display text or a qualified member as a dynamic sentence: %v", rows)
	}
}

func TestLocalColorAliasesRemainSubjectToThePalette(t *testing.T) {
	for _, decl := range []string{
		`type Base = ink.NRGBA; type Tone = Base; var face = Tone{A: 255}`,
		`type Tone = Base; type Base = ink.NRGBA; var face = Tone{R: 10}`,
		`func draw() { type Base = ink.NRGBA; type Tone = Base; _ = Tone{B: 20} }`,
	} {
		if rows := scanFragment(t, "shell/view.go", decl); len(rows) != 1 || compareInventory(nil, rows) == nil {
			t.Errorf("alias hid a raw color: %s, got %v", decl, rows)
		}
	}
}

func TestLocalMethodDoesNotBorrowAnImportName(t *testing.T) {
	rows := scanFragment(t, "shell/view.go", `
func render() {
	unit := struct{ Dp func(int) int }{Dp: func(n int) int { return n }}
	_ = unit.Dp(8)
}`)
	if len(rows) != 0 {
		t.Fatalf("a local method was mistaken for a unit conversion: %v", rows)
	}
}

func TestSerializedMachineIdentifiersDoNotCountAsMessages(t *testing.T) {
	files := fstest.MapFS{
		"access/frame.go": {Data: []byte(`package access
import "fmt"
const boundsMarker = "\x00dalgona.access:"
func mark(i int, name string) string {
	_ = fmt.Sprintf("Open %s", name)
	return fmt.Sprintf(boundsMarker+"%d", i)
}`)},
		"shell/notices.go": {Data: []byte(`package shell
import "fmt"
func mutationEntry(id, reason string) string {
	_ = fmt.Sprintf("op:%s", id)
	return fmt.Sprintf("Interrupt failed: %s", reason)
}`)},
	}
	rows, err := inventory(files)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"message\taccess/frame.go:mark\t\"fmt.Sprintf(\\\"Open %s\\\", name)\"",
		"message\tshell/notices.go:mutationEntry\t\"fmt.Sprintf(\\\"Interrupt failed: %s\\\", reason)\"",
	}
	if err := compareInventory(want, rows); err != nil {
		t.Fatal(err)
	}
}

func TestSceneSourcesCannotHideDesktopDebt(t *testing.T) {
	files := fstest.MapFS{
		"guitest/cases/case.go":      {Data: []byte(`package cases; import ("fmt"; "os"; str "strings"); func display(name string) string { return "Open " + name }; func longForm(i int) string { var checks str.Builder; fmt.Fprintf(&checks, "Build %02d: verify release notes and install steps.\n", i+1); return checks.String() }; func machine(i int, name string) string { var ids str.Builder; fmt.Fprintf(&ids, "q%d:%s\n", i+1, name); return ids.String() }; func diagnostic(name string) { fmt.Fprintf(os.Stderr, "diagnostic failed: %v\n", name) }`)},
		"guitest/cases/case_test.go": {Data: []byte(`package cases; func testLabel(name string) string { return "Expected " + name }`)},
	}
	rows, err := inventory(files)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"message\tguitest/cases/case.go:display\t\"\\\"Open \\\" + name\"", "message\tguitest/cases/case.go:longForm\t\"fmt.Fprintf(&checks, \\\"Build %02d: verify release notes and install steps.\\\\n\\\", i+1)\""}
	if err := compareInventory(want, rows); err != nil {
		t.Fatal(err)
	}
	dup := append(slices.Clone(rows), want[1])
	if compareInventory(want, dup) == nil {
		t.Fatalf("duplicate longForm row was accepted: %v", dup)
	}
}

func TestReplaceTemplatesOutsideMessageCatalogAreDebt(t *testing.T) {
	files := fstest.MapFS{
		"guitest/cases/case.go": {Data: []byte(`package cases; import ("fmt"; str "strings"); func question(header string) string { return str.Replace("What should the plan say about {section}?", "{section}", str.ToLower(header), 1) }; func checks(i int) string { var b str.Builder; b.WriteString(str.ReplaceAll("Build {number}: verify the notes.\n", "{number}", fmt.Sprint(i))); return b.String() }; func ready(name string) string { return str.NewReplacer("{name}", name).Replace("Waiting for {name}") }; func slash(p string) string { return str.ReplaceAll(p, "\\", "/") }; func fixed() string { return str.Replace("Open {target} now", "{target}", "settings", 1) }`)},
		"messages/catalog.go":   {Data: []byte(`package messages; import "strings"; func Waiting(name string) string { return strings.Replace("Waiting for {name}", "{name}", name, 1) }`)},
	}
	rows, err := inventory(files)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"message\tguitest/cases/case.go:question\t" + strconv.Quote(`str.Replace("What should the plan say about {section}?", "{section}", str.ToLower(header), 1)`),
		"message\tguitest/cases/case.go:checks\t" + strconv.Quote(`b.WriteString(str.ReplaceAll("Build {number}: verify the notes.\n", "{number}", fmt.Sprint(i)))`),
		"message\tguitest/cases/case.go:ready\t" + strconv.Quote(`str.NewReplacer("{name}", name).Replace("Waiting for {name}")`),
	}
	if err := compareInventory(want, rows); err != nil {
		t.Fatal(err)
	}
}
