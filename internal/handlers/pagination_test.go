package handlers

import "testing"

func TestParseLimit(t *testing.T) {
	// Each row is one ?limit= value and what must come out of it.
	tests := []struct {
		name    string
		raw     string
		want    int
		wantErr bool
	}{
		{name: "not sent uses the default", raw: "", want: defaultPageLimit},
		{name: "smallest allowed", raw: "1", want: 1},
		{name: "ordinary value", raw: "25", want: 25},
		{name: "exactly the maximum", raw: "200", want: maxPageLimit},
		{name: "one over the maximum is clamped", raw: "201", want: maxPageLimit},
		{name: "far over the maximum is clamped", raw: "1000000", want: maxPageLimit},
		{name: "zero is rejected", raw: "0", wantErr: true},
		{name: "negative is rejected", raw: "-5", wantErr: true},
		{name: "text is rejected", raw: "abc", wantErr: true},
		{name: "decimal is rejected", raw: "10.5", wantErr: true},
		{name: "number with spaces is rejected", raw: " 10 ", wantErr: true},
		{name: "number with trailing text is rejected", raw: "10;drop", wantErr: true},
		// Too large for an int: must be an error, never a huge or negative number.
		{name: "overflow is rejected", raw: "99999999999999999999999", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseLimit(tt.raw, defaultPageLimit, maxPageLimit)

			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseLimit(%q) = %d, want an error", tt.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseLimit(%q): unexpected error: %v", tt.raw, err)
			}
			if got != tt.want {
				t.Errorf("parseLimit(%q) = %d, want %d", tt.raw, got, tt.want)
			}
		})
	}
}

// Whatever the input, the result is either an error or a value from 1 to max.
// This is the property the endpoints rely on to stay cheap.
func TestParseLimitNeverExceedsBounds(t *testing.T) {
	inputs := []string{"", "0", "1", "49", "50", "51", "199", "200", "201", "500", "9223372036854775807", "-1", "+7", "0x10", "1e3", "٣"}

	for _, raw := range inputs {
		got, err := parseLimit(raw, defaultPageLimit, maxPageLimit)
		if err != nil {
			continue
		}
		if got < 1 || got > maxPageLimit {
			t.Errorf("parseLimit(%q) = %d, outside 1..%d", raw, got, maxPageLimit)
		}
	}
}

// The default and maximum are arguments, so another endpoint can use its own.
func TestParseLimitUsesTheGivenDefaultAndMax(t *testing.T) {
	if got, _ := parseLimit("", 10, 20); got != 10 {
		t.Errorf("default: got %d, want 10", got)
	}
	if got, _ := parseLimit("999", 10, 20); got != 20 {
		t.Errorf("max: got %d, want 20", got)
	}
}

func TestParseOffset(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    int
		wantErr bool
	}{
		{name: "not sent means the start", raw: "", want: 0},
		{name: "zero", raw: "0", want: 0},
		{name: "ordinary value", raw: "150", want: 150},
		// Past the end of the table is allowed; the query returns no rows.
		{name: "very large is allowed", raw: "5000000", want: 5000000},
		{name: "negative is rejected", raw: "-1", wantErr: true},
		{name: "text is rejected", raw: "abc", wantErr: true},
		{name: "decimal is rejected", raw: "1.5", wantErr: true},
		{name: "overflow is rejected", raw: "99999999999999999999999", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseOffset(tt.raw)

			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseOffset(%q) = %d, want an error", tt.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseOffset(%q): unexpected error: %v", tt.raw, err)
			}
			if got != tt.want {
				t.Errorf("parseOffset(%q) = %d, want %d", tt.raw, got, tt.want)
			}
		})
	}
}
