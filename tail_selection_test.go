package main

import (
	"fmt"
	"io"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/cellbuf"
	"github.com/muesli/termenv"
)

// Decode the actual ANSI output into terminal cells so these tests catch gaps
// in the highlight, misplaced characters, and colors leaking past a selection.
func terminalLine(s string) *cellbuf.Buffer {
	b := cellbuf.NewBuffer(ansi.StringWidth(s), 1)
	cellbuf.SetContent(b, s)
	return b
}

func useTrueColorLogStyles(t *testing.T) {
	t.Helper()
	r := lipgloss.NewRenderer(io.Discard)
	r.SetColorProfile(termenv.TrueColor)
	selection, search := tailSelectionStyle, searchHighlightStyle
	tailSelectionStyle = r.NewStyle().Foreground(selection.GetForeground()).Background(selection.GetBackground())
	searchHighlightStyle = r.NewStyle().Foreground(search.GetForeground()).Background(search.GetBackground()).Bold(true)
	t.Cleanup(func() { tailSelectionStyle, searchHighlightStyle = selection, search })
}

func TestColoredLogSelectionKeepsHighlightContinuous(t *testing.T) {
	useTrueColorLogStyles(t)
	const line = "\x1b[35m(RayWorker pid=361)\x1b[0m ERROR \x1b[31mfailed\x1b[39m: \x1b[44m/path/kernel.cubin\x1b[49m tail"
	plain := ansi.Strip(line)
	for _, tt := range []struct {
		name       string
		start, end int
		needle     string
	}{
		{name: "whole row", start: 0, end: len(plain)},
		{name: "start inside colored prefix", start: 7, end: 39},
		{name: "end inside colored prefix", start: 0, end: 9},
		{name: "selection takes priority over search", start: 9, end: 39, needle: "error"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rendered := renderDecoratedLine(line, tt.needle, tt.start, tt.end, true)
			if got := ansi.Strip(rendered); got != plain {
				t.Fatalf("selection changed visible log text: %q, want %q", got, plain)
			}
			got, original := terminalLine(rendered), terminalLine(line)
			selectedStyle := terminalLine(tailSelectionStyle.Render("x")).Cell(0, 0).Style
			for x := 0; x < len(plain); x++ {
				cell := got.Cell(x, 0)
				if cell == nil || cell.String() != string(plain[x]) {
					t.Fatalf("column %d text shifted: %+v", x, cell)
				}
				wantStyle := original.Cell(x, 0).Style
				if x >= tt.start && x < tt.end {
					wantStyle = selectedStyle
				}
				if !cell.Style.Equal(&wantStyle) {
					t.Fatalf("column %d has incorrect style: got %+v, want %+v", x, cell.Style, wantStyle)
				}
			}
		})
	}
}

func TestTailColoredSelectionCopiesVisibleTextAfterWheelAndRelease(t *testing.T) {
	useTrueColorLogStyles(t)
	for _, mode := range []TailMode{TailModeStdout, TailModeStderr} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			m := NewTailModel("1", "", "", 100, 16, mode)
			for i := 0; i < 40; i++ {
				line := fmt.Sprintf("\x1b[35mworker-%02d\x1b[0m ERROR \x1b[31mpayload\x1b[39m", i)
				m.stdoutLines = append(m.stdoutLines, line)
				m.stderrLines = append(m.stderrLines, line)
			}
			m.refreshViewportContent()
			m.enterCopyMode()
			for _, event := range []tea.MouseMsg{
				{X: 10, Y: 4, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft},
				{X: 13, Y: 6, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown},
				{X: 13, Y: 6, Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft},
			} {
				model, _ := m.Update(event)
				m = model.(TailModel)
			}
			want := []string{"ERROR payload"}
			for i := 5; i < 9; i++ {
				want = append(want, fmt.Sprintf("worker-%02d ERROR payload", i))
			}
			want = append(want, "worker-09 ERR")
			if text := m.selectedText(); text != strings.Join(want, "\n") {
				t.Fatalf("copy includes color codes or wrong columns: %q", text)
			}
			// A whole interior row must stay selected through the prefix reset.
			buf := cellbuf.NewBuffer(100, 16)
			cellbuf.SetContent(buf, m.View())
			selectedStyle := terminalLine(tailSelectionStyle.Render("x")).Cell(0, 0).Style
			for x := 0; x < len("worker-05 ERROR payload"); x++ {
				cell := buf.Cell(x, 5-3) // Wheel scrolls the viewport down 3 rows.
				if cell == nil || !cell.Style.Equal(&selectedStyle) {
					t.Fatalf("highlight interrupted at column %d: %+v", x, cell)
				}
			}
		})
	}
}

func TestTailSelectionUsesGraphemeColumns(t *testing.T) {
	m := NewTailModel("1", "", "", 80, 16, TailModeStdout)
	m.stdoutLines = []string{"\x1b[35m界👩‍💻e\u0301\x1b[0m ERROR"}
	m.refreshStdoutContent()
	m.enterCopyMode()
	for x, wantCol := range map[int]int{0: 0, 1: 0, 2: 2, 3: 2, 4: 4, 5: 5} {
		point, ok := m.paneSelectionPoint("stdout", x, 0, false)
		if !ok || point.col != wantCol {
			t.Fatalf("pointer x=%d maps to %+v, want column %d", x, point, wantCol)
		}
	}
	m.selectionPane = "stdout"
	m.selectionAnchor = selectionPoint{line: 0, col: 2}
	m.selectionCursor = selectionPoint{line: 0, col: 5}
	if got := m.selectedText(); got != "👩‍💻e\u0301" {
		t.Fatalf("selection split a grapheme or included escape codes: %q", got)
	}
}

func TestLogSearchKeepsVisibleTextAndColumnPositions(t *testing.T) {
	useTrueColorLogStyles(t)
	line := "\x1b[35mworker\x1b[0m error \x1b[31merror\x1b[39m done"
	got := renderLineForSearch(line, "error")
	if ansi.Strip(got) != ansi.Strip(line) || ansi.StringWidth(got) != ansi.StringWidth(line) {
		t.Fatalf("search changes the text or selection coordinates: %q", got)
	}
}

func TestWrappedLogSelectionPreservesColorsAndSpaces(t *testing.T) {
	useTrueColorLogStyles(t)
	m := NewTailModel("1", "", "", 24, 16, TailModeStdout)
	plain := strings.Repeat("word ", 12) + "/very/long/path/without/breaks/kernel.cubin"
	m.stdoutLines = []string{"\x1b[35m" + plain + "\x1b[0m", "last line"}
	m.refreshStdoutContent()
	m.enterCopyMode()
	original := cellbuf.NewBuffer(m.width, m.height)
	cellbuf.SetContent(original, m.View())
	m.selectionPane = "stdout"
	m.selectionAnchor = selectionPoint{line: 0, col: 3}
	m.selectionCursor = selectionPoint{line: 1, col: 7}
	m.refreshPaneContent("stdout")
	got := cellbuf.NewBuffer(m.width, m.height)
	cellbuf.SetContent(got, m.View())
	selectedStyle := terminalLine(tailSelectionStyle.Render("x")).Cell(0, 0).Style
	for y := 0; y < len(m.stdoutVisualLines); y++ {
		for x := 0; x < ansi.StringWidth(m.stdoutVisualLines[y]); x++ {
			want := original.Cell(x, y)
			style := want.Style
			if y == 0 && x >= 3 || y == 1 && x < 7 {
				style = selectedStyle
			}
			cell := got.Cell(x, y)
			if cell == nil || cell.String() != want.String() || !cell.Style.Equal(&style) {
				t.Fatalf("wrapped row %d column %d text/color corrupted: got %+v, want %+v with %+v", y, x, cell, want, style)
			}
		}
	}
	if text := m.selectedText(); text != plain[3:24+7] {
		t.Fatalf("wrapped selection changed whitespace: %q", text)
	}
	last := len(m.stdoutVisualLines) - 1
	m.selectionAnchor = selectionPoint{line: 0, col: 0}
	m.selectionCursor = selectionPoint{line: last, col: len("last line")}
	if text := m.selectedText(); text != plain+"\nlast line" {
		t.Fatalf("copy failed to distinguish visual wraps from real newlines: %q", text)
	}
}

func TestCopyFooterSummarizesSelectionAndFitsWidth(t *testing.T) {
	m := NewTailModel("1", "", "", 80, 16, TailModeStdout)
	m.selectionPane = "stdout"
	m.selectionAnchor = selectionPoint{line: 1, col: 3}
	m.selectionCursor = selectionPoint{line: 9, col: 0}
	for _, width := range []int{80, 60, 40, 20} {
		m.width = width
		footer := ansi.Strip(m.CopyFooterView())
		if ansi.StringWidth(footer) > width || strings.Contains(footer, "\n") {
			t.Fatalf("footer does not fit %d columns: %q", width, footer)
		}
		if !strings.Contains(footer, "y exit") || !strings.Contains(footer, "copy") {
			t.Fatalf("footer lost essential controls at width %d: %q", width, footer)
		}
		if width >= 40 && !strings.Contains(footer, "8 rows") {
			t.Fatalf("footer does not report selection size: %q", footer)
		}
	}
}
