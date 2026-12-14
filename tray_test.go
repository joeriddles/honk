package main

import (
	"slices"
	"strings"
	"testing"
)

func TestMenuLinesByRepo(t *testing.T) {
	as := []Action{
		{Kind: KindReview, Incoming: true, Repo: "o/a", Number: 1, Title: "a1", URL: "u1", Stack: Stack{Number: 7, Size: 2, Position: 1}},
		{Kind: KindReview, Incoming: true, Repo: "o/a", Number: 2, Title: "a2", URL: "u2", Stack: Stack{Number: 7, Size: 2, Position: 2}},
		{Kind: KindReview, Incoming: true, Repo: "o/b", Number: 3, Title: "b3", URL: "u3"},
		{Kind: KindReview, Incoming: true, Repo: "o/a", Number: 4, Title: "a4", URL: "u4"},
		{Kind: KindMerge, Repo: "o/b", Number: 5, Title: "b5", URL: "u5"},
	}
	var got []string
	for _, l := range menuLines(as, now, true) {
		got = append(got, strings.ReplaceAll(l.title, " ", "_"))
	}
	want := []string{
		"Waiting on you (4)",
		"📁 a · 3 PRs",
		"__📚 stack · 2 PRs",
		"____" + kindIcon[KindReview] + " review · #1 (1/2)  a1",
		"____" + kindIcon[KindReview] + " review · #2 (2/2)  a2",
		"__" + kindIcon[KindReview] + " review · #4  a4",
		"📁 b · 1 PR",
		"__" + kindIcon[KindReview] + " review · #3  b3",
		"Your PRs (1)",
		"📁 b · 1 PR",
		"__" + kindIcon[KindMerge] + " merge · #5  b5",
	}
	if !slices.Equal(got, want) {
		t.Errorf("menuLines =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestMenuLinesFlat(t *testing.T) {
	as := []Action{{Kind: KindReview, Incoming: true, Repo: "o/a", Number: 1, Title: "a1", URL: "u1"}}
	got := menuLines(as, now, false)
	if len(got) != 2 || got[1].title != kindIcon[KindReview]+" review · a#1  a1" || got[1].url != "u1" {
		t.Errorf("menuLines = %+v", got)
	}
}
