package attach

import "testing"

func TestCleanName(t *testing.T) {
	for _, tc := range []struct{ in, kind, want string }{
		{"shot.png", "image/png", "shot.png"},
		{"../../etc/passwd", "image/png", "passwd"},
		{`C:\Users\me\a.jpg`, "image/jpeg", "a.jpg"},
		{"a[b](c).gif", "image/gif", "abc.gif"},
		{"", "image/webp", "image.webp"},
		{"..", "image/png", "image.png"},
	} {
		if got := cleanName(tc.in, tc.kind); got != tc.want {
			t.Errorf("cleanName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := cleanName(repeat("가", 200)+".png", "image/png"); len(got) > 100 {
		t.Errorf("name not bounded: %d bytes", len(got))
	}
}

func repeat(s string, n int) string {
	out := ""
	for range n {
		out += s
	}
	return out
}

func TestWebPSize(t *testing.T) {
	// Minimal headers for the three WebP chunk kinds, 300x200.
	lossy := append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 \x00\x00\x00\x00\x00\x00\x00\x9d\x01\x2a"), 0x2c, 0x01, 0xc8, 0x00)
	lossless := append([]byte("RIFF\x00\x00\x00\x00WEBPVP8L\x00\x00\x00\x00\x2f"), 0x2b, 0xc1, 0x31, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00)
	extended := append([]byte("RIFF\x00\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x00\x00\x00\x00"), 0x2b, 0x01, 0x00, 0xc7, 0x00, 0x00, 0x00, 0x00)
	for name, data := range map[string][]byte{"lossy": lossy, "lossless": lossless, "extended": extended} {
		if w, h := webpSize(data); w != 300 || h != 200 {
			t.Errorf("%s: got %dx%d", name, w, h)
		}
	}
	if w, h := webpSize([]byte("RIFF")); w != 0 || h != 0 {
		t.Errorf("short input: %dx%d", w, h)
	}
}
