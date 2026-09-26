package actions

import (
	"strings"
	"testing"
)

func TestResolveImageFormat(t *testing.T) {
	for _, tc := range []struct {
		format, out string
		want        string
		wantErr     bool
	}{
		{"", "", "jpeg", false},
		{"", "shot.png", "png", false},
		{"", "shot.PNG", "png", false},
		{"", "shot.jpg", "jpeg", false},
		{"", "shot.jpeg", "jpeg", false},
		{"", "shot", "jpeg", false},
		{"", "shot.txt", "jpeg", false},
		{"png", "shot", "png", false},
		{"png", "shot.txt", "png", false},
		{"png", "shot.png", "png", false},
		{"jpg", "shot.jpeg", "jpeg", false},
		{"png", "shot.jpg", "", true},
		{"jpeg", "shot.png", "", true},
		{"", "shot.webp", "", true},
		{"", "shot.gif", "", true},
		{"png", "shot.webp", "", true},
	} {
		got, err := resolveImageFormat(tc.format, tc.out)
		if tc.wantErr {
			if err == nil || !strings.Contains(err.Error(), supportedImageFormats) {
				t.Errorf("resolveImageFormat(%q, %q) = %q, %v; want an error naming %s", tc.format, tc.out, got, err, supportedImageFormats)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("resolveImageFormat(%q, %q) = %q, %v; want %q", tc.format, tc.out, got, err, tc.want)
		}
	}
}
