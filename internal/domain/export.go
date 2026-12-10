package domain

import (
	"errors"
	"strings"
)

// KindInstallationExport is the document kind of an installation export.
const KindInstallationExport = "installation-export"

// InstallationExport is everything a rebuilt machine needs in order to become
// the machine that was lost: the installation's identity and configuration, the
// encrypted secret state, and a note of which release was running.
//
// It is a fourth versioned contract alongside the manifest, the installation
// and the backup manifest, and for the same reason: an export written today has
// to be readable by whatever manager an operator installs during an incident,
// which may be older or newer than the one that wrote it.
//
// What it deliberately does not contain is machine data. That is what `backup`
// is for. The channel marks are not machine data in that sense: they are what
// the installation's channels delivered, which it needs to refuse an older
// release again (RFC 0037 decision 5). Two artifacts describing the same deployment with different freshness
// would force an operator, mid-incident, to work out which one is current.
type InstallationExport struct {
	APIVersion APIVersion `yaml:"api_version" json:"api_version"`
	Kind       string     `yaml:"kind" json:"kind"`

	ExportedAt Time `yaml:"exported_at" json:"exported_at"`

	// ManagerVersion is the manager that produced this. Recorded for
	// diagnosis, never enforced: refusing an export because it was written
	// by a different manager is a refusal at the worst possible moment.
	ManagerVersion Version `yaml:"manager_version" json:"manager_version"`

	// SourceHost is the hostname the export was taken on. It is here so an
	// operator holding several exports can tell them apart, and so `import`
	// can say which machine's identity it is about to assume.
	SourceHost string `yaml:"source_host" json:"source_host,omitempty"`

	Installation Installation `yaml:"installation" json:"installation"`

	Secrets ExportedSecrets `yaml:"secrets" json:"secrets"`

	// Release records what was running, by identity rather than by path. A
	// release root is a path on a machine that no longer exists; the
	// version and digest are what let an operator fetch the same bundle
	// again and know they got the same bytes.
	Release ExportedRelease `yaml:"release" json:"release,omitempty"`

	// ChannelMarks are the newest release each followed channel delivered
	// (RFC 0037 decision 5): a rebuilt machine that forgot them could be
	// offered an older release by a channel that already served a newer
	// one. An older manager reads past the field.
	ChannelMarks ChannelMarks `yaml:"channel_marks,omitempty" json:"channel_marks,omitempty"`

	// ChannelIndexes are the index each followed channel last accepted
	// (RFC 0037 decision 31): a rebuilt machine that forgot a sequence
	// would accept a replayed older index. An older manager reads past the
	// field.
	ChannelIndexes ChannelIndexes `yaml:"channel_indexes,omitempty" json:"channel_indexes,omitempty"`
}

// ChannelMark is the newest release a channel delivered to this installation:
// fetched, checksummed and signature-checked, never merely advertised.
type ChannelMark struct {
	Version Version `yaml:"version" json:"version"`
	At      Time    `yaml:"at" json:"at"`
}

// ChannelMarks maps a channel, by its reference with credentials removed, to
// its mark.
type ChannelMarks map[string]ChannelMark

// ExportedSecrets carries the encrypted state, never plaintext.
type ExportedSecrets struct {
	// State is the encrypted document, byte for byte as it sits in
	// secrets.sops.yaml. It is copied rather than re-encrypted: the export
	// is only ever as readable as the recipients the state already had, and
	// re-encrypting would mean decrypting first, which an export has no
	// reason to do.
	State string `yaml:"state" json:"state"`

	// Recipients records who could decrypt the state when it was exported,
	// with the role of each. Import needs the roles: it drops the machine
	// key of the host that is gone and keeps everything else, which it
	// cannot do from the public keys alone.
	Recipients []ExportedRecipient `yaml:"recipients" json:"recipients"`
}

// ExportedRecipient is one public key and what it is for.
//
// The kind is a plain string rather than ports.RecipientKind because domain
// imports nothing from this repository, and the export format is a document
// schema rather than an interface. The two vocabularies are the same by
// construction and asserted equal by the export round-trip test.
type ExportedRecipient struct {
	PublicKey string `yaml:"public_key" json:"public_key"`
	Kind      string `yaml:"kind" json:"kind"`
	Comment   string `yaml:"comment,omitempty" json:"comment,omitempty"`

	// Suite is the key's, `age-x25519` or `age-mlkem768x25519`, for whoever
	// reads the file (RFC 0077 §5.7). Display only: import reads each key's
	// suite from the key itself, and an older manager reads past the field.
	Suite string `yaml:"suite,omitempty" json:"suite,omitempty"`
}

// ExportedRelease identifies the release that was installed.
type ExportedRelease struct {
	Name    string  `yaml:"name,omitempty" json:"name,omitempty"`
	Version Version `yaml:"version,omitempty" json:"version,omitempty"`
	Digest  string  `yaml:"digest,omitempty" json:"digest,omitempty"`
}

// IsZero reports whether no release was recorded.
func (r ExportedRelease) IsZero() bool { return r.Name == "" && r.Version.IsZero() }

// RecipientKindMachine and friends are the kind values an export uses. They
// mirror the port's recipient kinds; see ExportedRecipient.
const (
	RecipientKindMachine  = "machine"
	RecipientKindRecovery = "recovery"
	RecipientKindOperator = "operator"
)

// Validate checks an export is usable before anything on the target machine is
// touched.
//
// Every problem is reported at once. An operator rebuilding a machine during an
// incident should learn about all of them in one run rather than discovering
// the next one after each fix.
func (e InstallationExport) Validate() error {
	var v validationErrors

	if e.APIVersion == "" {
		v.add("api_version", "is required")
	} else if !isSupportedAPIVersion(e.APIVersion) {
		return IncompatibleError(ErrUnknownAPIVersion,
			"export api_version %q is not supported", e.APIVersion).
			WithHint("this manager reads: %s", joinAPIVersions(SupportedAPIVersions))
	}
	if e.Kind != KindInstallationExport {
		v.add("kind", "must be %q, got %q", KindInstallationExport, e.Kind)
	}

	if err := e.Installation.Validate(); err != nil {
		// A newer manager's installation, a `crypto` floor's included, is
		// refused by version, exit 9 with its hint, as an unknown
		// api_version is: listed as a field, it read as a damaged file.
		if errors.Is(err, ErrIncompatible) {
			return err
		}
		v.add("installation", "%s", AsError(err).Message)
	}

	if strings.TrimSpace(e.Secrets.State) == "" {
		// An export with no secret state describes an installation
		// whose secrets cannot be recovered, which is the one thing the
		// format exists to carry.
		v.add("secrets.state", "is required; an export without it cannot restore any secret")
	}
	if len(e.Secrets.Recipients) == 0 {
		v.add("secrets.recipients", "is required; without it import cannot tell "+
			"the lost machine's key from the recovery key")
	}

	var recovery, other int
	for i, r := range e.Secrets.Recipients {
		if strings.TrimSpace(r.PublicKey) == "" {
			v.add("secrets.recipients", "entry %d has no public key", i)
			continue
		}
		switch r.Kind {
		case RecipientKindMachine:
		case RecipientKindRecovery:
			recovery++
		default:
			other++
		}
	}
	// The whole point of an export is that some key which is not the lost
	// machine's can open it. One that carries only the dead host's key is a
	// file nobody can ever read, and saying so here is far better than
	// saying it during the recovery it was taken for.
	if recovery+other == 0 && len(e.Secrets.Recipients) > 0 {
		v.add("secrets.recipients", "the only recipient is the exporting machine's own key, "+
			"so nothing else can decrypt this export")
	}

	// An unnamed channel or an unset version would write a mark that guards
	// nothing, or a floor at zero that admits every release.
	for channel, mark := range e.ChannelMarks {
		if strings.TrimSpace(channel) == "" {
			v.add("channel_marks", "an entry names no channel")
		}
		if mark.Version.IsZero() {
			v.add("channel_marks", "the entry for %q has no version", channel)
		}
	}
	// An index with no sequence would accept any replay, and one with no
	// release would refuse every bundle the channel serves.
	for channel, idx := range e.ChannelIndexes {
		if strings.TrimSpace(channel) == "" {
			v.add("channel_indexes", "an entry names no channel")
		}
		if idx.Sequence <= 0 {
			v.add("channel_indexes", "the entry for %q has no sequence", channel)
		}
		if !contentDigest(idx.Digest) || !contentDigest(idx.Release.Digest) {
			v.add("channel_indexes", "the entry for %q does not give its digests as sha256", channel)
		}
		if idx.Release.Version.IsZero() || idx.ExpiresAt.IsZero() {
			v.add("channel_indexes", "the entry for %q names no release or no expiry", channel)
		}
	}

	return v.err()
}

// NonMachineRecipients returns the recipients that survive an import: everyone
// except the machine whose host is being replaced.
func (e InstallationExport) NonMachineRecipients() []ExportedRecipient {
	out := make([]ExportedRecipient, 0, len(e.Secrets.Recipients))
	for _, r := range e.Secrets.Recipients {
		if r.Kind == RecipientKindMachine {
			continue
		}
		out = append(out, r)
	}
	return out
}

// DisplayKey is an age public key as a table or a doctor detail shows it:
// whole when an operator can compare it by eye, as an X25519 key's 62
// characters are, and abbreviated when nobody reads it whole, as a hybrid
// key's 1,959 are (RFC 0077 log, E14). Never for a key printed as a value to
// copy, and never in JSON, which carry keys whole.
func DisplayKey(k string) string {
	const whole = 62
	if len(k) <= whole {
		return k
	}
	return k[:12] + "…" + k[len(k)-6:]
}
