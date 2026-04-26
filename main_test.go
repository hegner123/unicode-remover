package main

import (
	"os"
	"path/filepath"
	"testing"
)

// bs is a single backslash. Built from bytes to avoid escape-handling
// confusion in source/tooling pipelines.
var bs = string([]byte{0x5C})

func TestTransformDecode(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
		n    int
	}{
		{"apostrophe", "it" + bs + "u0027s", "it's", 1},
		{"capital A", bs + "u0041BC", "ABC", 1},
		{"latin small e acute", "caf" + bs + "u00e9", "café", 1},
		{"uppercase hex", "caf" + bs + "u00E9", "café", 1},
		{"multiple", bs + "u0048" + bs + "u0069", "Hi", 2},
		{"mixed with text", "pre " + bs + "u0027 mid " + bs + "u0041 post", "pre ' mid A post", 2},
		{"surrogate pair grinning face", bs + "uD83D" + bs + "uDE00", "\U0001F600", 1},
		{"variable form", bs + "u{1F600}", "\U0001F600", 1},
		{"capital U form", bs + "U0001F600", "\U0001F600", 1},
		{"variable form 1 digit", bs + "u{41}", "A", 1},
		{"capital U BMP", bs + "U00000041", "A", 1},
		{"no escapes", "plain text 123", "plain text 123", 0},
		{"empty", "", "", 0},
		{"backslash alone", bs, bs, 0},
		{"backslash u alone", bs + "u", bs + "u", 0},
		{"incomplete 3 hex", bs + "u012", bs + "u012", 0},
		{"non-hex", bs + "uZZZZ", bs + "uZZZZ", 0},
		{"unclosed brace", bs + "u{1F600 oops", bs + "u{1F600 oops", 0},
		{"empty braces", bs + "u{}", bs + "u{}", 0},
		{"lone high surrogate", bs + "uD800", bs + "uD800", 0},
		{"lone low surrogate", bs + "uDC00", bs + "uDC00", 0},
		{"out of range", bs + "U00110000", bs + "U00110000", 0},
		{"max valid", bs + "U0010FFFF", "\U0010FFFF", 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, n := transform([]byte(tc.in), ModeDecode)
			if string(got) != tc.want {
				t.Errorf("transform(%q) = %q, want %q", tc.in, string(got), tc.want)
			}
			if n != tc.n {
				t.Errorf("count = %d, want %d", n, tc.n)
			}
		})
	}
}

func TestTransformDelete(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
		n    int
	}{
		{"basic", "it" + bs + "u0027s", "its", 1},
		{"multiple", bs + "u0048" + bs + "u0069 there", " there", 2},
		{"surrogate pair counts as one", bs + "uD83D" + bs + "uDE00!", "!", 1},
		{"variable form", "x" + bs + "u{1F600}y", "xy", 1},
		{"no matches preserved", "plain", "plain", 0},
		{"invalid escape preserved", bs + "uZZZZ", bs + "uZZZZ", 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, n := transform([]byte(tc.in), ModeDelete)
			if string(got) != tc.want {
				t.Errorf("transform(%q) = %q, want %q", tc.in, string(got), tc.want)
			}
			if n != tc.n {
				t.Errorf("count = %d, want %d", n, tc.n)
			}
		})
	}
}

func TestExecuteWritesFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.txt")
	original := "line1: it" + bs + "u0027s great\nline2: caf" + bs + "u00E9\n"
	if err := os.WriteFile(path, []byte(original), 0644); err != nil {
		t.Fatalf("setup: %v", err)
	}

	r, err := execute(path, ModeDecode, true, false)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if r.Status != "modified" {
		t.Errorf("status = %q, want modified", r.Status)
	}
	if r.Replacements != 2 {
		t.Errorf("replacements = %d, want 2", r.Replacements)
	}
	if r.Backup == "" {
		t.Error("expected backup path, got empty")
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read result: %v", err)
	}
	want := "line1: it's great\nline2: café\n"
	if string(got) != want {
		t.Errorf("file = %q, want %q", string(got), want)
	}

	bak, err := os.ReadFile(r.Backup)
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if string(bak) != original {
		t.Errorf("backup not preserved: got %q, want %q", string(bak), original)
	}
}

func TestExecuteDryRun(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.txt")
	original := "it" + bs + "u0027s"
	if err := os.WriteFile(path, []byte(original), 0644); err != nil {
		t.Fatalf("setup: %v", err)
	}

	r, err := execute(path, ModeDecode, true, true)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if r.Status != "would_modify" {
		t.Errorf("status = %q, want would_modify", r.Status)
	}
	if r.Replacements != 1 {
		t.Errorf("replacements = %d, want 1", r.Replacements)
	}
	if r.Backup != "" {
		t.Errorf("dry_run should not create backup, got %q", r.Backup)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read after dry_run: %v", err)
	}
	if string(got) != original {
		t.Errorf("file changed during dry_run: got %q, want %q", string(got), original)
	}

	if _, err := os.Stat(path + ".bak"); !os.IsNotExist(err) {
		t.Errorf("dry_run created .bak: %v", err)
	}
}

func TestExecuteNoMatches(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.txt")
	original := "nothing to do here"
	if err := os.WriteFile(path, []byte(original), 0644); err != nil {
		t.Fatalf("setup: %v", err)
	}

	r, err := execute(path, ModeDecode, true, false)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if r.Status != "no_matches" {
		t.Errorf("status = %q, want no_matches", r.Status)
	}
	if r.Backup != "" {
		t.Errorf("no_matches should not create backup, got %q", r.Backup)
	}
	if _, err := os.Stat(path + ".bak"); !os.IsNotExist(err) {
		t.Errorf("backup should not exist: %v", err)
	}
}

func TestExecuteNoBackup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(path, []byte("x"+bs+"u0041y"), 0644); err != nil {
		t.Fatalf("setup: %v", err)
	}

	r, err := execute(path, ModeDecode, false, false)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if r.Backup != "" {
		t.Errorf("backup=false but got path %q", r.Backup)
	}
	if _, err := os.Stat(path + ".bak"); !os.IsNotExist(err) {
		t.Errorf("expected no .bak, got: %v", err)
	}
}

func TestExecuteInvalidMode(t *testing.T) {
	if _, err := execute("/tmp/whatever", "shred", true, false); err == nil {
		t.Error("expected error for invalid mode, got nil")
	}
}

func TestExecuteMissingFile(t *testing.T) {
	if _, err := execute("/tmp/does-not-exist-1f6a8c", ModeDecode, true, false); err == nil {
		t.Error("expected error for missing file, got nil")
	}
}

func TestMatchEscapeDoesNotConsumeOnFailure(t *testing.T) {
	in := []byte(bs + "uZZZZ")
	consumed, _, ok := matchEscape(in, 0)
	if ok {
		t.Error("expected no match for non-hex")
	}
	if consumed != 0 {
		t.Errorf("consumed = %d, want 0", consumed)
	}
}

func TestParseHex(t *testing.T) {
	cases := []struct {
		in   string
		want uint32
		ok   bool
	}{
		{"0", 0, true},
		{"FF", 0xFF, true},
		{"ff", 0xFF, true},
		{"DeadBeef", 0xDEADBEEF, true},
		{"", 0, false},
		{"GHI", 0, false},
		{"123456789", 0, false},
	}
	for _, tc := range cases {
		got, ok := parseHex([]byte(tc.in))
		if ok != tc.ok || got != tc.want {
			t.Errorf("parseHex(%q) = (%x, %v), want (%x, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}
