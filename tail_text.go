package main

import (
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/cellbuf"
)

// Use terminal-style wrapping to preserve every space and fit long paths.
// Each visual row carries its own color state so selecting a preceding row
// cannot erase the original colors on a wrapped continuation.
func wrapLogLine(line string, width int) string {
	// Match the viewport's four-space tab rendering before measuring columns.
	line = strings.ReplaceAll(line, "\t", "    ")
	wrapped := ansi.Hardwrap(line, width, true)
	if !strings.Contains(wrapped, "\n") || !strings.Contains(wrapped, "\x1b") && !strings.Contains(wrapped, "\x9b") {
		return wrapped
	}

	var b strings.Builder
	var style cellbuf.Style
	p := ansi.NewParser()
	state := byte(ansi.NormalState)
	for len(wrapped) > 0 {
		seq, _, n, nextState := ansi.DecodeSequence(wrapped, state, p)
		if n == 0 {
			// Keep making progress on malformed UTF-8 in a log stream.
			seq, n, nextState = wrapped[:1], 1, ansi.NormalState
		}
		if seq == "\n" {
			b.WriteString(ansi.ResetStyle)
			b.WriteByte('\n')
			b.WriteString(style.Sequence())
		} else {
			b.WriteString(seq)
			if (strings.HasPrefix(seq, "\x1b[") || strings.HasPrefix(seq, "\x9b")) && p.Command() == 'm' {
				cellbuf.ReadStyle(p.Params(), &style)
			}
		}
		wrapped = wrapped[n:]
		state = nextState
	}
	return b.String()
}

func renderLineForSearch(line, needle string) string {
	if needle == "" {
		return line
	}
	return highlightMatches(line, needle)
}

func renderDecoratedLine(line, needle string, selStart, selEnd int, selected bool) string {
	if !selected {
		return renderLineForSearch(line, needle)
	}
	prefix := ansi.Cut(line, 0, selStart)
	selection := ansi.Strip(ansi.Cut(line, selStart, selEnd))
	suffix := ansi.Cut(line, selEnd, ansi.StringWidth(line))

	var b strings.Builder
	b.WriteString(renderLineForSearch(prefix, needle))
	// A log's embedded SGR resets must not erase the selection, and search
	// highlights must not add padding or punch holes through it. Replaying the
	// suffix's ANSI sequences restores its original log colors afterwards.
	b.WriteString(ansi.ResetStyle)
	b.WriteString(tailSelectionStyle.Render(selection))
	b.WriteString(ansi.ResetStyle)
	b.WriteString(renderLineForSearch(suffix, needle))
	return b.String()
}

func highlightMatches(line, needle string) string {
	plain := ansi.Strip(line)
	if needle == "" || strings.TrimSpace(plain) == "" {
		return line
	}

	lowerLine := strings.ToLower(plain)
	needle = strings.ToLower(needle)
	runes := []rune(plain)
	var b strings.Builder
	previousCol := 0
	i := 0
	for i < len(lowerLine) {
		idx := strings.Index(lowerLine[i:], needle)
		if idx == -1 {
			break
		}
		start := i + idx
		end := start + len(needle)
		// Case folding may change UTF-8 byte lengths, so map through rune
		// positions before converting the original text to terminal columns.
		startCol := ansi.StringWidth(string(runes[:utf8.RuneCountInString(lowerLine[:start])]))
		endCol := ansi.StringWidth(string(runes[:utf8.RuneCountInString(lowerLine[:end])]))
		b.WriteString(ansi.Cut(line, previousCol, startCol))
		b.WriteString(ansi.ResetStyle)
		b.WriteString(searchHighlightStyle.Render(ansi.Strip(ansi.Cut(line, startCol, endCol))))
		b.WriteString(ansi.ResetStyle)
		previousCol = endCol
		i = end
	}
	if i == 0 {
		return line
	}
	b.WriteString(ansi.Cut(line, previousCol, ansi.StringWidth(line)))
	return b.String()
}
