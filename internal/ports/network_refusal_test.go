package ports_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// Another project's container is disconnected; one of the installation's own
// one-off runs, a migration or a task, is waited for, since disconnecting it
// would break it.
func TestARefusedNetworkReCreateSaysWhatToDoWithEach(t *testing.T) {
	guest := ports.NetworkAttachment{Network: "demo_edge", Container: "guest"}
	run := ports.NetworkAttachment{Network: "demo_edge", Container: "demo-migrate-run-1a2b", OneOff: true}

	for name, tc := range map[string]struct {
		attached          []ports.NetworkAttachment
		message, hint     []string
		notMessage, notIn string
	}{
		"another project's": {
			attached: []ports.NetworkAttachment{guest},
			message:  []string{"a container of another project is attached to: guest on demo_edge"},
			hint:     []string{"disconnect guest from demo_edge", "no container was touched"},
			notIn:    "wait",
		},
		"the installation's run": {
			attached:   []ports.NetworkAttachment{run},
			message:    []string{"one-off run of this installation", "demo-migrate-run-1a2b on demo_edge"},
			hint:       []string{"wait for it to finish", "no container was touched"},
			notMessage: "another project",
			notIn:      "disconnect demo-migrate-run-1a2b from",
		},
		"both": {
			attached: []ports.NetworkAttachment{run, guest},
			message:  []string{"guest on demo_edge", "demo-migrate-run-1a2b on demo_edge", "one-off run of this installation"},
			hint:     []string{"disconnect guest from demo_edge", "wait for", "no container was touched"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			err := domain.AsError(ports.RefuseNetworkAttachments(tc.attached))
			for _, want := range tc.message {
				assert.Contains(t, err.Message, want)
			}
			for _, want := range tc.hint {
				assert.Contains(t, err.Hint, want)
			}
			if tc.notMessage != "" {
				assert.NotContains(t, err.Message, tc.notMessage)
			}
			if tc.notIn != "" {
				assert.NotContains(t, err.Hint, tc.notIn)
			}
		})
	}
}

// Nothing attached is nothing to refuse: a caller that forwards an empty
// inspection must not turn a clean start into a refusal.
func TestNothingAttachedRefusesNothing(t *testing.T) {
	assert.NoError(t, ports.RefuseNetworkAttachments(nil))
	assert.NoError(t, ports.RefuseNetworkAttachments([]ports.NetworkAttachment{}))
}
