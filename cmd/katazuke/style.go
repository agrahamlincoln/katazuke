package main

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
)

// textStyle styles inline terminal text. Output is downsampled to what
// stdout supports, so piped output, dumb terminals and NO_COLOR get no
// color escape codes.
type textStyle struct {
	style lipgloss.Style
}

func newTextStyle(s lipgloss.Style) textStyle {
	// Render expands tabs to spaces by default; inline text keeps them.
	return textStyle{style: s.TabWidth(lipgloss.NoTabConversion)}
}

// Sprint styles the operands, formatted as with fmt.Sprint.
func (t textStyle) Sprint(a ...any) string {
	return t.render(fmt.Sprint(a...))
}

// Sprintf styles the operands, formatted as with fmt.Sprintf.
func (t textStyle) Sprintf(format string, a ...any) string {
	return t.render(fmt.Sprintf(format, a...))
}

// render styles each line on its own. Render on a multi-line string pads
// every line to the widest one, which would add trailing spaces to
// multi-line text such as git error output.
func (t textStyle) render(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if line != "" {
			lines[i] = t.style.Render(line)
		}
	}
	return lipgloss.Sprint(strings.Join(lines, "\n"))
}

var (
	bold   = newTextStyle(lipgloss.NewStyle().Bold(true))
	dim    = newTextStyle(lipgloss.NewStyle().Foreground(lipgloss.BrightBlack))
	green  = newTextStyle(lipgloss.NewStyle().Foreground(lipgloss.Green))
	yellow = newTextStyle(lipgloss.NewStyle().Foreground(lipgloss.Yellow))
	red    = newTextStyle(lipgloss.NewStyle().Foreground(lipgloss.Red))
)
