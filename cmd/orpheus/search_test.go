package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestRunSearch(t *testing.T) {
	const fixtures = "../../testdata/search/fixtures"
	tests := []struct {
		name    string
		args    []string
		wantErr bool
		want    []string
	}{
		{
			name: "fixture query",
			args: []string{"-fake", "-fixtures", fixtures, "daft punk harder better faster stronger"},
			want: []string{"Confident: yes", "Chosen: Daft Punk - Harder, Better, Faster, Stronger", "watch?v=hbfsSong001"},
		},
		{name: "no fake flag", args: []string{"daft punk"}, wantErr: true},
		{name: "missing fixtures folder", args: []string{"-fake", "-fixtures", "no-such-dir", "x"}, wantErr: true},
		{name: "help", args: []string{"-h"}},
		{name: "empty query", args: []string{"-fake", "-fixtures", fixtures}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			err := runSearch(context.Background(), tt.args, &out)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v\noutput:\n%s", err, tt.wantErr, out.String())
			}
			for _, w := range tt.want {
				if !strings.Contains(out.String(), w) {
					t.Errorf("output missing %q:\n%s", w, out.String())
				}
			}
		})
	}
}
