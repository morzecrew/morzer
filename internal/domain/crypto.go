package domain

// Crypto is the installation's floor for each cryptographic purpose (RFC 0076
// §5.3). A purpose with no entry is in its lowest mode, `compatible`, as every
// installation was before the section existed. Only a named, journaled
// operation raises a floor, and nothing routine lowers one.
type Crypto struct {
	// Secrets is the floor of the secret state and everything encrypted to
	// its recipients: backups and the export (RFC 0077 §5.5).
	Secrets *CryptoSecrets `yaml:"secrets,omitempty" json:"secrets,omitempty"`
}

// SecretsMode is the secrets floor recorded in state, CryptoCompatible when
// none is.
func (c *Crypto) SecretsMode() CryptoMode {
	if c == nil || c.Secrets == nil || c.Secrets.Mode == "" {
		return CryptoCompatible
	}
	return c.Secrets.Mode
}

// CryptoMode is a purpose's floor (RFC 0076 §5.2).
type CryptoMode string

const (
	// CryptoCompatible takes keys of either suite, one suite to a set.
	CryptoCompatible CryptoMode = "compatible"

	// CryptoHybrid holds the secret state to hybrid post-quantum age keys,
	// written by `secret recipients migrate --to hybrid`.
	CryptoHybrid CryptoMode = "hybrid"
)

// CryptoSecrets is what the migration to hybrid keys records (RFC 0077 §5.5,
// step 7).
type CryptoSecrets struct {
	Mode CryptoMode `yaml:"mode" json:"mode"`

	// Since is when the state moved to Mode. A backup taken before it is
	// encrypted to the keys the state left, so the old recovery identities
	// matter while one is retained (log, PR 2a, decision 8).
	Since Time `yaml:"since" json:"since"`

	// RecoveryProved is when the operator last answered a challenge
	// encrypted to each recovery key (RFC 0077 §5.5, step 3; RFC 0076
	// decision 4).
	RecoveryProved Time `yaml:"recovery_proved" json:"recovery_proved"`
}

// validate refuses a mode this manager does not know: read as the lowest, it
// would be a floor lowered by a hand edit or a newer manager's state.
func (c *Crypto) validate(v *validationErrors) {
	if c == nil || c.Secrets == nil {
		return
	}
	switch c.Secrets.Mode {
	case CryptoCompatible, CryptoHybrid:
	default:
		v.add("crypto.secrets.mode", "is %q; this manager knows %q and %q", c.Secrets.Mode, CryptoCompatible, CryptoHybrid)
	}
}
