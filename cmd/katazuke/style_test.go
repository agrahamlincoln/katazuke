package main

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

const styleSample = "fatal: not a\tgit repository\n\nhint: short"

func TestTextStyle_PlainWhenStdoutIsNotTerminal(t *testing.T) {
	setStdoutProfile(t, colorprofile.NoTTY)

	for name, s := range map[string]textStyle{"bold": bold, "dim": dim, "red": red} {
		if got := s.Sprint(styleSample); got != styleSample {
			t.Errorf("%s.Sprint = %q, want unstyled %q", name, got, styleSample)
		}
	}
	if got := green.Sprintf("%d repo(s)", 3); got != "3 repo(s)" {
		t.Errorf("green.Sprintf = %q, want %q", got, "3 repo(s)")
	}
}

func TestTextStyle_ColorKeepsTextShape(t *testing.T) {
	setStdoutProfile(t, colorprofile.ANSI)

	got := red.Sprint(styleSample)
	if !strings.Contains(got, "\x1b[") {
		t.Fatalf("red.Sprint = %q, want ANSI styling", got)
	}
	// No padding to a block, no tab expansion, empty lines left alone.
	if plain := ansi.Strip(got); plain != styleSample {
		t.Errorf("stripped output = %q, want %q", plain, styleSample)
	}
}

// setStdoutProfile forces the color profile lipgloss detected for stdout.
func setStdoutProfile(t *testing.T, p colorprofile.Profile) {
	t.Helper()
	orig := lipgloss.Writer.Profile
	lipgloss.Writer.Profile = p
	t.Cleanup(func() { lipgloss.Writer.Profile = orig })
}
