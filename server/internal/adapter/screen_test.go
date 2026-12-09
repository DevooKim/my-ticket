package adapter

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTailScreen(t *testing.T) {
	var lines []string
	for i := range 100 {
		lines = append(lines, "line"+strings.Repeat("x", i%3)+"  ")
	}
	got := strings.Split(TailScreen(strings.Join(lines, "\r\n")+"\n\n  \n"), "\n")
	if len(got) != ScreenLines || strings.HasSuffix(got[0], " ") || got[len(got)-1] != "line" {
		t.Fatalf("lines kept: %d, first %q, last %q", len(got), got[0], got[len(got)-1])
	}
	long := strings.Repeat("가", 500) + "\n" + strings.Repeat("나", 1200) + "\n" + strings.Repeat("다", 1200)
	out := TailScreen(long)
	if len(out) > ScreenBytes || !strings.HasSuffix(out, "다") || !strings.HasPrefix(out, "나") {
		t.Fatalf("byte cap: %d bytes starting %q", len(out), out[:3])
	}
	huge := TailScreen(strings.Repeat("가", 5000))
	if len(huge) > ScreenBytes || !utf8.ValidString(huge) || huge == "" {
		t.Fatalf("one long line: %d bytes, valid %v", len(huge), utf8.ValidString(huge))
	}
}
