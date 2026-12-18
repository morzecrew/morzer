package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/morzecrew/morzer/internal/domain"
)

// PowerShell reads the typographic single quotes as an apostrophe too, so each
// is written twice, as an apostrophe is.
func TestPowerShellQuoteDoublesEverySingleQuote(t *testing.T) {
	for in, want := range map[string]string{
		`C:\Tools\morzer`:         `'C:\Tools\morzer'`,
		`C:\Tools\O'Brien`:        `'C:\Tools\O''Brien'`,
		"C:\\Tools\\O\u2018Brien": "'C:\\Tools\\O\u2018\u2018Brien'",
		"C:\\Tools\\O\u2019Brien": "'C:\\Tools\\O\u2019\u2019Brien'",
		"C:\\Tools\\O\u201aBrien": "'C:\\Tools\\O\u201a\u201aBrien'",
		"C:\\Tools\\O\u201bBrien": "'C:\\Tools\\O\u201b\u201bBrien'",
	} {
		assert.Equal(t, want, domain.PowerShellQuote(in), in)
	}
}
