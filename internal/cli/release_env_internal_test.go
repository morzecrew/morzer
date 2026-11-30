package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// envRelease is a release named demo whose secrets deliver variables to the
// services given, one secret a service.
func envRelease(services map[string]string) (domain.Release, domain.SecretSchema) {
	rel := domain.Release{Manifest: domain.Manifest{Metadata: domain.Metadata{Name: "demo"}}}
	var schema domain.SecretSchema
	for service, variable := range services {
		schema.Secrets = append(schema.Secrets, domain.SecretDeclaration{
			Name: service + "_secret", Env: variable, Services: []string{service},
		})
	}
	return rel, schema
}

// A service defined in a file verify could not read, behind an include it
// does not follow, is not known to name no env file (#464).
func TestTheEnvFileChecksSkipAServiceTheReadFilesDoNotDefine(t *testing.T) {
	rel, schema := envRelease(map[string]string{"app": "PW"})
	read := ports.BundleFiles{NamesEnvFiles: true, ServicesPartial: true, Services: []string{"db"}}
	assert.Empty(t, envFileProblems(rel, schema, read, ""))
}
