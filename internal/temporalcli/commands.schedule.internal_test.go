package temporalcli

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFormatDuration(t *testing.T) {
	tests := []struct {
		d        time.Duration
		expected string
	}{
		{0, "0s"},
		{100 * time.Nanosecond, "100ns"},
		{250 * time.Microsecond, "250µs"},
		// Multi-letter units must stay in one piece: "500m s" reads as minutes.
		{500 * time.Millisecond, "500ms"},
		{350*time.Millisecond + 123*time.Microsecond, "350.123ms"},
		{1500 * time.Millisecond, "1.5s"},
		{90 * time.Second, "1m 30s"},
		{90*time.Second + 500*time.Millisecond, "1m 30.5s"},
		{2 * time.Hour, "2h 0m 0s"},
		{72 * time.Hour, "3d 0h 0m 0s"},
		{25*time.Hour + 30*time.Minute, "1d 1h 30m 0s"},
	}
	for _, tt := range tests {
		t.Run(tt.d.String(), func(t *testing.T) {
			require.Equal(t, tt.expected, formatDuration(tt.d))
		})
	}
}
