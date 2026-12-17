package launchd

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
)

// The first form of each kind launchd cannot run as written, refused at
// `config set` rather than rounded.
func TestACalendarLaunchdCannotRunIsRefusedSayingWhy(t *testing.T) {
	for expr, why := range map[string]string{
		"*:0/5":                   `"0/5" is not one minute`,
		"*-*-* 02:30:15":          "the seconds must be 00",
		"2026-*-* 02:30":          "launchd has no year",
		"*-*-* 02:30 UTC":         "not a weekday, a date and a time",
		"*-*-* 02..04:00":         `"02..04" is not one hour`,
		"*-*-* 02,14:00":          `"02,14" is not one hour`,
		"*-*-* 02:*":              "every minute of an hour",
		"Mon *-*-01 04:00":        "only when it is also a given day of the month",
		"Sat..Sun 09:00":          "runs past Saturday",
		"Someday 09:00":           `"Someday" is not a weekday`,
		"*-13-01 03:00":           `"13" is not one month`,
		"*-*-32 03:00":            `"32" is not one day`,
		"*-*-* 24:00":             `"24" is not one hour`,
		"*-*-* +3:00":             `"+3" is not one hour`,
		"*-*-1..7 03:00":          `"1..7" is not one day`,
		"*-*-*":                   "is not a time",
		"Mon 09:00 *-*-* 01:00":   "not a weekday, a date and a time",
		"*-*-* 02:30:00 Europe/X": "not a weekday, a date and a time",
	} {
		t.Run(expr, func(t *testing.T) {
			err := (&Supervisor{}).ValidateSchedule(context.Background(), expr)
			require.ErrorIs(t, err, domain.ErrValidation)
			assert.Contains(t, err.Error(), why)
		})
	}
}
