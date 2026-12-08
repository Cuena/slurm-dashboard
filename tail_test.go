package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func runTeaCmd(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}

	msg := cmd()
	if msg == nil {
		return nil
	}

	if batch, ok := msg.(tea.BatchMsg); ok {
		var msgs []tea.Msg
		for _, subcmd := range batch {
			msgs = append(msgs, runTeaCmd(subcmd)...)
		}
		return msgs
	}

	return []tea.Msg{msg}
}

func TestTailBottomInBothModeAffectsOnlyActivePaneAndDoesNotPageUp(t *testing.T) {
	m := NewTailModel("1", "", "", 80, 12, TailModeBoth)
	m.mode = TailModeBoth
	m.activePane = 0

	m.stdoutLines = m.stdoutLines[:0]
	m.stderrLines = m.stderrLines[:0]
	for i := 0; i < 200; i++ {
		m.stdoutLines = append(m.stdoutLines, fmt.Sprintf("stdout line %d", i))
		m.stderrLines = append(m.stderrLines, fmt.Sprintf("stderr line %d", i))
	}
	m.refreshViewportContent()

	// Put the inactive pane somewhere mid-buffer so we can verify it doesn't move.
	m.stderrView.YOffset = 7

	model, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'b'}})
	updated := model.(TailModel)

	if !updated.stdoutView.AtBottom() {
		t.Fatalf("expected active stdout pane to be at bottom after 'b', got YOffset=%d", updated.stdoutView.YOffset)
	}
	if updated.stderrView.YOffset != 7 {
		t.Fatalf("expected inactive stderr pane YOffset to remain unchanged, got %d", updated.stderrView.YOffset)
	}
}

func TestTailTopInBothModeAffectsOnlyActivePane(t *testing.T) {
	m := NewTailModel("1", "", "", 80, 12, TailModeBoth)
	m.mode = TailModeBoth
	m.activePane = 1

	m.stdoutLines = m.stdoutLines[:0]
	m.stderrLines = m.stderrLines[:0]
	for i := 0; i < 200; i++ {
		m.stdoutLines = append(m.stdoutLines, fmt.Sprintf("stdout line %d", i))
		m.stderrLines = append(m.stderrLines, fmt.Sprintf("stderr line %d", i))
	}
	m.refreshViewportContent()

	// Put the inactive pane somewhere non-zero so we can verify it doesn't move.
	m.stdoutView.YOffset = 9
	m.stderrView.YOffset = 11

	model, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}})
	updated := model.(TailModel)

	if updated.stderrView.YOffset != 0 {
		t.Fatalf("expected active stderr pane to be at top after 't', got YOffset=%d", updated.stderrView.YOffset)
	}
	if updated.stdoutView.YOffset != 9 {
		t.Fatalf("expected inactive stdout pane YOffset to remain unchanged, got %d", updated.stdoutView.YOffset)
	}
}

func TestTailSelectedTextAcrossOffscreenRange(t *testing.T) {
	m := NewTailModel("1", "", "", 80, 14, TailModeStdout)
	for i := 0; i < 50; i++ {
		m.stdoutLines = append(m.stdoutLines, fmt.Sprintf("line-%02d-value", i))
	}
	m.refreshStdoutContent()

	m.selectionPane = "stdout"
	m.selectionAnchor = selectionPoint{line: 3, col: 2}
	m.selectionCursor = selectionPoint{line: 12, col: 6}

	got := m.selectedText()
	lines := strings.Split(got, "\n")
	if len(lines) != 10 {
		t.Fatalf("expected 10 selected lines, got %d", len(lines))
	}
	if lines[0] != "ne-03-value" {
		t.Fatalf("unexpected first selected line: %q", lines[0])
	}
	if lines[len(lines)-1] != "line-1" {
		t.Fatalf("unexpected last selected line: %q", lines[len(lines)-1])
	}
}

func TestTailSelectionDoesNotInsertNewlinesAtVisualWraps(t *testing.T) {
	m := NewTailModel("1", "", "", 24, 12, TailModeStdout)
	m.stdoutLines = []string{strings.Repeat("word ", 20)}
	m.refreshStdoutContent()
	visual := m.paneVisualLines("stdout")
	if len(visual) < 2 {
		t.Fatalf("expected wrapped visual lines")
	}
	m.selectionPane = "stdout"
	m.selectionAnchor = selectionPoint{line: 0, col: 0}
	m.selectionCursor = selectionPoint{line: len(visual) - 1, col: ansi.StringWidth(visual[len(visual)-1])}
	if got := m.selectedText(); got != m.stdoutLines[0] {
		t.Fatalf("visual wrapping must preserve copied spaces and text: %q, want %q", got, m.stdoutLines[0])
	}
}

func TestTailCopyModeEnablesMouseAndRestoresSettings(t *testing.T) {
	for _, mouseEnabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("mouse=%v", mouseEnabled), func(t *testing.T) {
			m := NewTailModel("1", "", "", 80, 16, TailModeBoth)
			m.mouseEnabled = mouseEnabled
			m.activePane = 1
			m.stacked = true
			m.copyFeedback = "old feedback"
			model, enterCmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
			m = model.(TailModel)
			if !m.copyMode || !m.mouseEnabled || m.following || m.mode != TailModeStderr || m.showBorders {
				t.Fatalf("copy mode did not enable mouse selection for the active pane: %+v", m)
			}
			if (enterCmd != nil) == mouseEnabled {
				t.Fatal("expected mouse command only when enabling mouse input")
			}
			if m.copyFeedback != "" {
				t.Fatal("copy mode retained feedback from a previous copy")
			}
			model, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
			m = model.(TailModel)
			if m.copyMode || m.mouseEnabled != mouseEnabled || m.mode != TailModeBoth || !m.showBorders || !m.stacked || m.activePane != 1 {
				t.Fatal("leaving copy mode did not restore the previous settings")
			}
		})
	}
}

func TestTailCopyModeDragWheelReleaseAndCopy(t *testing.T) {
	for _, mode := range []TailMode{TailModeStdout, TailModeStderr} {
		t.Run(fmt.Sprintf("mode=%d", mode), func(t *testing.T) {
			m := NewTailModel("1", "", "", 80, 16, mode)
			for i := 0; i < 100; i++ {
				m.stdoutLines = append(m.stdoutLines, fmt.Sprintf("out-%03d payload", i))
				m.stderrLines = append(m.stderrLines, fmt.Sprintf("err-%03d payload", i))
			}
			m.refreshViewportContent()
			model, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
			m = model.(TailModel)
			pane, prefix := "stdout", "out"
			if mode == TailModeStderr {
				pane, prefix = "stderr", "err"
			}
			// Exercise wheel reversal, motion after scrolling, and release. All
			// must agree on the endpoint while the initial anchor stays fixed.
			events := []tea.MouseMsg{
				{X: 0, Y: 4, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft},
				{X: 7, Y: 6, Action: tea.MouseActionMotion, Button: tea.MouseButtonLeft},
				{X: 7, Y: 6, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown},
				{X: 7, Y: 6, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown},
				{X: 7, Y: 6, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelUp},
				{X: 7, Y: 6, Action: tea.MouseActionMotion, Button: tea.MouseButtonLeft},
				{X: 7, Y: 6, Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft},
			}
			for i, event := range events {
				model, _ = m.Update(event)
				m = model.(TailModel)
				if m.selectionPane != pane || m.selectionAnchor != (selectionPoint{line: 4, col: 0}) {
					t.Fatalf("event %d moved the anchor: pane=%s anchor=%+v", i, m.selectionPane, m.selectionAnchor)
				}
				point, _ := m.paneSelectionPoint(pane, event.X, event.Y, true)
				if m.selectionCursor != point {
					t.Fatalf("event %d detached endpoint from pointer: got %+v want %+v", i, m.selectionCursor, point)
				}
			}
			if m.selecting {
				t.Fatal("release did not finish the drag")
			}
			wantLines := []string{}
			for i := 4; i < 9; i++ {
				wantLines = append(wantLines, fmt.Sprintf("%s-%03d payload", prefix, i))
			}
			wantLines = append(wantLines, prefix+"-009")
			want := strings.Join(wantLines, "\n")
			if got := m.selectedText(); got != want {
				t.Fatalf("selected text = %q, want %q", got, want)
			}
			model, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlY})
			m = model.(TailModel)
			if cmd == nil || m.copyFeedback != fmt.Sprintf("copied %d bytes", len(want)) {
				t.Fatalf("Ctrl+y did not copy the selected text: %q", m.copyFeedback)
			}
		})
	}
}

func TestTailCopyModeViewMatchesSelectionGeometry(t *testing.T) {
	m := NewTailModel("1", "", "", 80, 16, TailModeStdout)
	m.stdoutLines = []string{"first-visible-line", "second-visible-line"}
	m.refreshStdoutContent()
	m.enterCopyMode()

	geom, ok := m.paneGeometry("stdout")
	if !ok {
		t.Fatalf("expected stdout geometry")
	}
	rendered := strings.Split(m.View(), "\n")
	if geom.contentY >= len(rendered) || !strings.Contains(rendered[geom.contentY], "first-visible-line") {
		t.Fatalf("selection geometry row %d does not contain the first rendered log line", geom.contentY)
	}
}

func TestTailLongPathHeaderStaysOnOneLine(t *testing.T) {
	m := NewTailModel("1", strings.Repeat("/very-long-directory", 12)+"/job.out", "", 80, 16, TailModeStdout)
	m.stdoutLines = []string{"first log line"}
	m.refreshStdoutContent()
	viewLines := strings.Split(m.View(), "\n")
	toolbarHeight := lipgloss.Height(m.renderToolbar())
	geom, ok := m.paneGeometry("stdout")
	if !ok {
		t.Fatalf("expected stdout geometry")
	}
	if geom.contentY != toolbarHeight+2 {
		t.Fatalf("expected exactly one header and one border row, toolbar=%d contentY=%d", toolbarHeight, geom.contentY)
	}
	if geom.contentY >= len(viewLines) || !strings.Contains(viewLines[geom.contentY], "first log line") {
		t.Fatalf("long path pushed log content away from expected row")
	}
}

func TestTailPaneSwitchExitsCopyMode(t *testing.T) {
	m := NewTailModel("1", "", "", 80, 16, TailModeStdout)
	m.enterCopyMode()
	model, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	updated := model.(TailModel)
	if updated.copyMode {
		t.Fatalf("expected pane switch to exit copy mode")
	}
	if updated.mode != TailModeStderr {
		t.Fatalf("expected stderr mode, got %v", updated.mode)
	}
}

func TestLimitUTF8BytesDoesNotSplitRune(t *testing.T) {
	got, truncated := limitUTF8Bytes("ab€cd", 4)
	if !truncated {
		t.Fatalf("expected truncation")
	}
	if got != "ab" {
		t.Fatalf("expected complete UTF-8 prefix, got %q", got)
	}
}

func TestTailSearchUsesVisualWrappedLineOffsets(t *testing.T) {
	m := NewTailModel("1", "", "", 24, 12, TailModeStdout)
	m.stdoutLines = []string{strings.Repeat("word ", 20), "needle"}
	m.refreshStdoutContent()
	m.performSearch("needle", true)
	if m.stdoutView.YOffset < 2 {
		t.Fatalf("expected match after wrapped visual lines, got offset %d", m.stdoutView.YOffset)
	}
}

func TestTailMouseWheelExtendsSelectionWhileDragging(t *testing.T) {
	m := NewTailModel("1", "", "", 90, 20, TailModeStdout)
	for i := 0; i < 120; i++ {
		m.stdoutLines = append(m.stdoutLines, fmt.Sprintf("line-%03d payload", i))
	}
	m.refreshStdoutContent()

	geom, _ := m.paneGeometry("stdout")
	startX, startY := geom.contentX, geom.contentY+2
	model, _ := m.Update(tea.MouseMsg{
		X:      startX,
		Y:      startY,
		Action: tea.MouseActionPress,
		Button: tea.MouseButtonLeft,
		Type:   tea.MouseLeft,
	})
	m = model.(TailModel)

	for i := 0; i < 8; i++ {
		model, _ = m.Update(tea.MouseMsg{
			X:      startX,
			Y:      startY,
			Action: tea.MouseActionPress,
			Button: tea.MouseButtonWheelDown,
			Type:   tea.MouseWheelDown,
		})
		m = model.(TailModel)
	}

	if !m.selecting {
		t.Fatalf("expected selection drag to remain active while wheeling")
	}
	if m.selectionCursor.line <= m.selectionAnchor.line {
		t.Fatalf("expected cursor line to advance while wheeling; anchor=%d cursor=%d", m.selectionAnchor.line, m.selectionCursor.line)
	}
	if m.selectionAnchor.line >= m.stdoutView.YOffset {
		t.Fatalf("expected anchor to be off-screen after wheeling; anchor=%d yOffset=%d", m.selectionAnchor.line, m.stdoutView.YOffset)
	}

	selected := m.selectedText()
	if selected == "" {
		t.Fatalf("expected non-empty selection after drag+wheel")
	}
	expectedLines := m.selectionCursor.line - m.selectionAnchor.line + 1
	if gotLines := strings.Count(selected, "\n") + 1; gotLines != expectedLines {
		t.Fatalf("expected %d selected lines, got %d", expectedLines, gotLines)
	}
}

func TestTailWheelUpKeepsAnchorAttachedToContent(t *testing.T) {
	m := NewTailModel("1", "", "", 90, 20, TailModeStdout)
	for i := 0; i < 120; i++ {
		m.stdoutLines = append(m.stdoutLines, fmt.Sprintf("line-%03d payload", i))
	}
	m.refreshStdoutContent()
	m.stdoutView.YOffset = 50
	m.selectionPane = "stdout"
	m.selectionAnchor = selectionPoint{line: 60, col: 8}
	m.selectionCursor = selectionPoint{line: 52, col: 4}
	m.selecting = true

	geom, _ := m.paneGeometry("stdout")
	model, _ := m.Update(tea.MouseMsg{
		X: geom.contentX + 4, Y: geom.contentY + 2,
		Action: tea.MouseActionPress, Button: tea.MouseButtonWheelUp,
	})
	updated := model.(TailModel)
	if updated.selectionAnchor != m.selectionAnchor {
		t.Fatalf("wheel moved the original anchor: %+v", updated.selectionAnchor)
	}
	if updated.selectionCursor != (selectionPoint{line: 49, col: 4}) {
		t.Fatalf("wheel did not keep the endpoint under the pointer: %+v", updated.selectionCursor)
	}
}

func TestTailDragSelectionAutoScrollsNearBottom(t *testing.T) {
	m := NewTailModel("1", "", "", 90, 20, TailModeStdout)
	for i := 0; i < 160; i++ {
		m.stdoutLines = append(m.stdoutLines, fmt.Sprintf("line-%03d payload", i))
	}
	m.refreshStdoutContent()

	geom, ok := m.paneGeometry("stdout")
	if !ok {
		t.Fatalf("expected stdout geometry")
	}
	x := geom.contentX + 1
	startY := geom.contentY + 1

	model, _ := m.Update(tea.MouseMsg{
		X:      x,
		Y:      startY,
		Action: tea.MouseActionPress,
		Button: tea.MouseButtonLeft,
		Type:   tea.MouseLeft,
	})
	m = model.(TailModel)

	dragY := geom.contentY + geom.contentHeight + 2
	for i := 0; i < 8; i++ {
		model, _ = m.Update(tea.MouseMsg{
			X:      x,
			Y:      dragY,
			Action: tea.MouseActionMotion,
			Button: tea.MouseButtonLeft,
			Type:   tea.MouseMotion,
		})
		m = model.(TailModel)
	}

	if m.stdoutView.YOffset <= 0 {
		t.Fatalf("expected drag selection to auto-scroll down, got YOffset=%d", m.stdoutView.YOffset)
	}
	if m.selectionCursor.line <= m.selectionAnchor.line {
		t.Fatalf("expected selection to extend beyond anchor after auto-scroll; anchor=%d cursor=%d", m.selectionAnchor.line, m.selectionCursor.line)
	}

	selected := m.selectedText()
	if selected == "" {
		t.Fatalf("expected non-empty selection after auto-scroll drag")
	}
}

func TestTailSelectionAutoScrollTickContinuesWithoutMouseMotion(t *testing.T) {
	m := NewTailModel("1", "", "", 90, 20, TailModeStdout)
	for i := 0; i < 220; i++ {
		m.stdoutLines = append(m.stdoutLines, fmt.Sprintf("line-%03d payload", i))
	}
	m.refreshStdoutContent()

	geom, ok := m.paneGeometry("stdout")
	if !ok {
		t.Fatalf("expected stdout geometry")
	}
	x := geom.contentX + 1
	startY := geom.contentY + 1

	model, _ := m.Update(tea.MouseMsg{
		X:      x,
		Y:      startY,
		Action: tea.MouseActionPress,
		Button: tea.MouseButtonLeft,
		Type:   tea.MouseLeft,
	})
	m = model.(TailModel)

	edgeY := geom.contentY + geom.contentHeight + 2
	model, cmd := m.Update(tea.MouseMsg{
		X:      x,
		Y:      edgeY,
		Action: tea.MouseActionMotion,
		Button: tea.MouseButtonLeft,
		Type:   tea.MouseMotion,
	})
	m = model.(TailModel)

	if cmd == nil {
		t.Fatalf("expected initial drag past edge to schedule auto-scroll")
	}
	if !m.selectionAutoScrollPending {
		t.Fatalf("expected auto-scroll to be pending after edge drag")
	}

	initialOffset := m.stdoutView.YOffset
	initialCursor := m.selectionCursor.line

	for i := 0; i < 3; i++ {
		model, cmd = m.Update(selectionAutoScrollMsg{session: m.session})
		m = model.(TailModel)
	}

	if m.stdoutView.YOffset <= initialOffset {
		t.Fatalf("expected timer-driven auto-scroll to continue without more mouse motion, initial=%d final=%d", initialOffset, m.stdoutView.YOffset)
	}
	if m.selectionCursor.line <= initialCursor {
		t.Fatalf("expected selection cursor to continue advancing, initial=%d final=%d", initialCursor, m.selectionCursor.line)
	}
	if cmd == nil {
		t.Fatalf("expected auto-scroll to keep scheduling while cursor stays beyond the edge")
	}
}

func TestTailIgnoresStaleSessionMessages(t *testing.T) {
	stale := NewTailModel("1", "", "", 80, 12, TailModeStdout)
	current := NewTailModel("1", "", "", 80, 12, TailModeStdout)
	if stale.session == current.session {
		t.Fatalf("expected distinct tail sessions, got %d", current.session)
	}

	current.stdoutLines = append(current.stdoutLines, "current line")
	current.refreshStdoutContent()

	model, _ := current.Update(tailStartMsg{
		session:      stale.session,
		pane:         "stdout",
		initialLines: []string{"stale initial"},
		startErr:     fmt.Errorf("stale"),
	})
	current = model.(TailModel)
	if got := strings.Join(current.stdoutLines, "\n"); strings.Contains(got, "stale initial") {
		t.Fatalf("stale start message should be ignored, got %q", got)
	}

	model, _ = current.Update(logLineMsg{
		session:  stale.session,
		pane:     "stdout",
		err:      io.EOF,
		terminal: true,
	})
	current = model.(TailModel)
	if got := strings.Join(current.stdoutLines, "\n"); strings.Contains(got, "EOF (tail exited)") {
		t.Fatalf("stale EOF should be ignored, got %q", got)
	}
}

func TestTailShowBothStartsMissingPaneFromStdoutMode(t *testing.T) {
	m := NewTailModel("1", "", "", 80, 12, TailModeStdout)

	model, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	updated := model.(TailModel)

	if updated.mode != TailModeBoth {
		t.Fatalf("expected mode to switch to both, got %v", updated.mode)
	}
	if !updated.stdoutStarted {
		t.Fatalf("expected stdout pane to remain started")
	}
	if !updated.stderrStarted {
		t.Fatalf("expected stderr pane to be marked started after switching to both")
	}

	msgs := runTeaCmd(cmd)
	if len(msgs) != 1 {
		t.Fatalf("expected one start message, got %d", len(msgs))
	}

	start, ok := msgs[0].(tailStartMsg)
	if !ok {
		t.Fatalf("expected tailStartMsg, got %T", msgs[0])
	}
	if start.pane != "stderr" {
		t.Fatalf("expected missing stderr pane to start, got %q", start.pane)
	}
}

func TestTailShowStdoutStartsMissingPaneFromStderrMode(t *testing.T) {
	m := NewTailModel("1", "", "", 80, 12, TailModeStderr)

	model, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'o'}})
	updated := model.(TailModel)

	if updated.mode != TailModeStdout {
		t.Fatalf("expected mode to switch to stdout, got %v", updated.mode)
	}
	if !updated.stdoutStarted {
		t.Fatalf("expected stdout pane to be marked started after switching to stdout")
	}
	if !updated.stderrStarted {
		t.Fatalf("expected stderr pane to remain started")
	}

	msgs := runTeaCmd(cmd)
	if len(msgs) != 1 {
		t.Fatalf("expected one start message, got %d", len(msgs))
	}

	start, ok := msgs[0].(tailStartMsg)
	if !ok {
		t.Fatalf("expected tailStartMsg, got %T", msgs[0])
	}
	if start.pane != "stdout" {
		t.Fatalf("expected missing stdout pane to start, got %q", start.pane)
	}
}

func TestTailSearchConsumesStartupAndKeepsReading(t *testing.T) {
	m := NewTailModel("101", "", "", 80, 24, TailModeStdout)
	m.inSearchMode = true
	start := tailStartMsg{
		session: m.session,
		pane:    "stdout",
		reader:  bufio.NewReader(strings.NewReader("first output\nsecond output\n")),
	}
	model, cmd := m.Update(start)
	m = model.(TailModel)
	reachedEOF := false
	for range 3 {
		messages := runTeaCmd(cmd)
		if len(messages) == 0 {
			break
		}
		for _, msg := range messages {
			if line, ok := msg.(logLineMsg); ok && line.terminal {
				reachedEOF = true
			}
			model, cmd = m.Update(msg)
			m = model.(TailModel)
		}
	}
	if !reachedEOF || !m.inSearchMode || !strings.Contains(strings.Join(m.stdoutLines, "\n"), "first output\nsecond output") {
		t.Fatalf("search interrupted log consumption: EOF=%v lines=%q", reachedEOF, m.stdoutLines)
	}
}

func TestTailExitCancelsQueuedStartup(t *testing.T) {
	m := NewTailModel("101", "/unused/log", "", 80, 24, TailModeStdout)
	start := m.startTailCmd("stdout", m.stdoutPath)
	_, cleanup := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	runTeaCmd(cleanup)
	msg := start().(tailStartMsg)
	if !errors.Is(msg.startErr, context.Canceled) || msg.cmd != nil {
		runTeaCmd(cleanupProcessCmd(msg.cmd, msg.pipe))
		t.Fatalf("queued startup ran after exit: %v", msg.startErr)
	}
}

func TestTailLateStartupReapsProcessAndClosesPipe(t *testing.T) {
	if _, err := exec.LookPath("tail"); err != nil {
		t.Skip("tail unavailable")
	}
	path := filepath.Join(t.TempDir(), "log")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewTailModel("101", path, "", 80, 24, TailModeStdout)
	start := m.startTailCmd("stdout", path)().(tailStartMsg)
	if start.startErr != nil {
		t.Fatal(start.startErr)
	}
	cleanup := cleanupProcessCmd(start.cmd, start.pipe)
	t.Cleanup(func() {
		m.cancelSession()
		if start.cmd.ProcessState == nil {
			runTeaCmd(cleanup)
		}
	})
	model, _ := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = model.(TailModel)
	_, staleCleanup := m.Update(start)
	runTeaCmd(staleCleanup)
	if start.cmd.ProcessState == nil {
		t.Fatal("stale tail process was not waited for")
	}
	if _, err := start.pipe.Stat(); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("stale pipe remains open: %v", err)
	}
}

func TestTailStreamsHistoryAndWritesDuringSearch(t *testing.T) {
	if _, err := exec.LookPath("tail"); err != nil {
		t.Skip("tail unavailable")
	}
	path := filepath.Join(t.TempDir(), "log")
	if err := os.WriteFile(path, []byte("history line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewTailModel("101", path, "", 80, 24, TailModeStdout)
	start := m.startTailCmd("stdout", path)().(tailStartMsg)
	if start.startErr != nil {
		t.Fatal(start.startErr)
	}
	cleanup := cleanupProcessCmd(start.cmd, start.pipe)
	t.Cleanup(func() { m.cancelSession(); runTeaCmd(cleanup) })
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = file.WriteString("appended line\n")
	file.Close()
	if err != nil {
		t.Fatal(err)
	}
	m.inSearchMode = true
	model, cmd := m.Update(start)
	m = model.(TailModel)
	for !strings.Contains(strings.Join(m.stdoutLines, "\n"), "appended line") {
		results := make(chan []tea.Msg, 1)
		go func(read tea.Cmd) { results <- runTeaCmd(read) }(cmd)
		select {
		case messages := <-results:
			if len(messages) == 0 {
				t.Fatal("log read chain stopped during search")
			}
			for _, msg := range messages {
				model, cmd = m.Update(msg)
				m = model.(TailModel)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("tail did not deliver appended output")
		}
	}
	if got := strings.Join(m.stdoutLines, "\n"); got != "history line\nappended line" {
		t.Fatalf("log history or appended content was lost or repeated: %q", got)
	}
}
