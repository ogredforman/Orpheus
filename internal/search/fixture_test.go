package search

import "testing"

func TestFixtureKey(t *testing.T) {
	tests := []struct{ in, want string }{
		{"Daft Punk Harder, Better, Faster, Stronger", "daft-punk-harder-better-faster-stronger"},
		{"  Don't Stop Believin'  ", "don-t-stop-believin"},
		{"Beyoncé — Halo", "beyoncé-halo"},
		{"https://music.youtube.com/watch?v=hbfsSong001", "https-music-youtube-com-watch-v-hbfssong001"},
		{"!!!", ""},
	}
	for _, tt := range tests {
		if got := FixtureKey(tt.in); got != tt.want {
			t.Errorf("FixtureKey(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
