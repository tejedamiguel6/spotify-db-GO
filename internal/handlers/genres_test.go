package handlers

import (
	"reflect"
	"testing"
)

func TestSplitGenres(t *testing.T) {
	tests := []struct {
		name   string
		values []string
		want   []string
	}{
		{
			name:   "splits on commas and trims spaces",
			values: []string{"darkwave, cold wave,post-punk"},
			want:   []string{"darkwave", "cold wave", "post-punk"},
		},
		{
			name:   "keeps each genre once, in order of first appearance",
			values: []string{"darkwave, post-punk", "black metal", "post-punk, shoegaze", "darkwave"},
			want:   []string{"darkwave", "post-punk", "black metal", "shoegaze"},
		},
		{
			name:   "skips empty pieces",
			values: []string{"darkwave, , post-punk,", "   "},
			want:   []string{"darkwave", "post-punk"},
		},
		{
			name:   "no values gives an empty list, not nil",
			values: nil,
			want:   []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := splitGenres(tt.values)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("splitGenres(%q) = %q, want %q", tt.values, got, tt.want)
			}
		})
	}
}
