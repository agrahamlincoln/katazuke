package main

import (
	"testing"

	"github.com/charmbracelet/colorprofile"

	"github.com/agrahamlincoln/katazuke/internal/sync"
)

func TestSyncTally(t *testing.T) {
	setStdoutProfile(t, colorprofile.NoTTY)

	results := []sync.Result{
		{RepoName: "a", Status: sync.Synced, Message: "pulled 3 commits"},
		{RepoName: "b", Status: sync.Synced},
		{RepoName: "c", Status: sync.UpToDate},
		{RepoName: "d", Status: sync.Switched, Message: "graham/x merged, switched to main"},
		{RepoName: "e", Status: sync.Skipped, Message: "dirty working tree"},
		{RepoName: "f", Status: sync.Failed, Message: "pull failed"},
		{RepoName: "g", Status: sync.UpToDate},
	}
	var tally syncTally
	out := captureStdout(t, func() {
		for _, r := range results {
			tally.record(r)
		}
	})

	want := "  [synced] a: pulled 3 commits\n" +
		"  [synced] b\n" +
		"  [switched] d: graham/x merged, switched to main\n" +
		"  [skip] e: dirty working tree\n" +
		"  [fail] f: pull failed\n"
	if out != want {
		t.Errorf("record output:\n%q\nwant:\n%q", out, want)
	}
	if got, want := tally.summary(false), "Synced 2, up-to-date 2, switched 1, skipped 1, failed 1"; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
	if got, want := tally.summary(true), "Synced 2, up-to-date 2, switched 1, skipped 1, failed 1 (dry run)"; got != want {
		t.Errorf("dry-run summary = %q, want %q", got, want)
	}
}
