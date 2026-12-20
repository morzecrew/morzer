// Package uitest holds the typed reports the CLI's golden tests render, so
// the console's tests draw the same reports (RFC 0083 row 5, T4). Only tests
// import it.
package uitest

import (
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui/views"
)

// Report is one report and the words its rendering must contain.
type Report struct {
	Name   string
	Value  any
	Fields []string

	// Verbatim marks a report whose whole output is a value something
	// substitutes, so the measure does not apply to it.
	Verbatim bool
}

// The reports every rendering test runs against.
//
// Built here rather than captured from a live run, so the density rule and the
// widths are pinned independently of what a real machine's checks happen to
// find. Each carries the words its rendering must not lose.

func logical(n int64) *int64 { return &n }

func version(s string) domain.Version {
	v, err := domain.ParseVersion(s)
	if err != nil {
		panic(err)
	}
	return v
}

func StatusReports() []Report {
	healthy := ops.Status{
		Product:        "demo",
		InstallationID: "inst_01KZP9ZZTKTQE1SS3JRZ0000",
		Profile:        "embedded",
		Profiles:       []string{"embedded"},
		PublicURL:      "https://demo.example",
		SupportURL:     "https://support.example/demo",
		CurrentRelease: &domain.ReleaseRecord{Version: version("1.2.0")},
		Following: &ops.Following{
			Channel: "oci://registry.example/demo/bundle:stable", Polled: true,
			Schedule: "Sun *-*-* 04:00:00", AutoApply: true,
		},
		Services: []ports.ServiceState{
			{Name: "app", State: "running", Health: ports.HealthHealthy},
			{Name: "postgres", State: "running", Health: ports.HealthHealthy},
		},
		Health: []ports.HealthResult{
			{Name: "http", OK: true, Message: "200 in 12ms"},
		},
		LastBackup: &ops.BackupSummary{ID: "bkp_01KZP9ZZTK", Age: "2h"},
		LastOperation: &domain.OperationRecord{
			ID: "op_01KZP9ZZTK", Type: domain.OpTypeApply, Status: domain.StatusSucceeded,
		},
	}

	// Everything that only appears when something is wrong, in one report:
	// a sandbox banner, a staged release nobody applied, a stopped service,
	// a failing health probe, a held lock, an operation needing hands, and
	// a problem long enough to wrap.
	troubled := ops.Status{
		Product:         "demo",
		InstallationID:  "inst_01KZP9ZZTKTQE1SS3JRZ0000",
		Mode:            "sandbox",
		Profile:         "embedded,xdns",
		Profiles:        []string{"embedded", "xdns"},
		PublicURL:       "https://demo.example",
		CurrentRelease:  &domain.ReleaseRecord{Version: version("1.2.0")},
		PreviousRelease: &domain.ReleaseRecord{Version: version("1.1.0")},
		StagedRelease:   &domain.UpdateCandidate{Version: version("1.3.0")},
		Following:       &ops.Following{Channel: "oci://registry.example/demo/bundle:main"},
		Services: []ports.ServiceState{
			{Name: "app", State: "running", Health: ports.HealthHealthy},
			{Name: "background-worker", State: "exited", ExitCode: 137},
		},
		Health: []ports.HealthResult{
			{Name: "http", OK: false, Message: "connection refused after 3 attempts"},
		},
		LastOperation: &domain.OperationRecord{
			ID: "op_01KZP9ZZTK", Type: domain.OpTypeUpdate, Status: domain.StatusFailed,
		},
		LockHeldBy: &ports.LockOwner{
			Type: string(domain.OpTypeBackup), OperationID: "op_01KZPA1111", PID: 4242,
		},
		NeedsAttention: []ops.Attention{{OperationRecord: domain.OperationRecord{
			ID: "op_01KZPA2222", Type: domain.OpTypeRestore,
			Error: &domain.Error{
				Message: "the database was restored but the volume copy did not finish",
				Hint:    "run `morzer restore --resume bkp_01KZP9ZZTK` or restore the volumes by hand",
			},
		}}},
		Problems: []string{
			"the container registry could not be reached, so this report cannot say " +
				"whether a newer release is available",
		},
	}

	return []Report{
		{
			Name:  "status-healthy",
			Value: healthy,
			Fields: []string{
				"demo", "1.2.0", "embedded", "postgres", "running", "bkp_01KZP9ZZTK",
				"bundle:stable", "Sun *-*-* 04:00:00",
			},
		},
		{
			Name:  "status-troubled",
			Value: troubled,
			Fields: []string{
				"sandbox", "1.3.0", "background-worker", "exited (137)",
				"connection refused", "op_01KZPA2222", "pid 4242", "registry",
				"update.check is off",
			},
		},
	}
}

// ListReports are the four hand-rolled printf tables this wave replaced, plus
// the three listings that grew from the same component.
//
// They carry the shapes those tables broke on: a secret name longer than the
// 28 the format string reserved, a release in every role including previous,
// an unreachable target whose error is a sentence, and a comment nobody set.
func ListReports() []Report {
	at := domain.NewTime(time.Date(2026, 8, 10, 9, 15, 0, 0, time.UTC))

	return []Report{
		{
			Name: "secrets",
			Value: []ports.SecretMetadata{
				{Name: "db_password", Fingerprint: "ec778838e623", Length: 32, LastChanged: at},
				{Name: "session_signing_key_for_the_web_tier", Fingerprint: "b7d4e86ea2e5", Length: 64, LastChanged: at},
				{Name: "smtp_password", Fingerprint: "0f1a2b3c4d5e", Length: 24},
			},
			Fields: []string{"db_password", "session_signing_key_for_the_web_tier", "ec778838e623", "unknown"},
		},
		{
			Name: "secrets-described",
			Value: views.DescribedSecrets{
				Secrets: []ports.SecretMetadata{
					{Name: "db_password", Fingerprint: "ec778838e623", Length: 32, LastChanged: at},
					{Name: "legacy_token", Fingerprint: "0f1a2b3c4d5e", Length: 24},
				},
				Schema: domain.SecretSchema{Secrets: []domain.SecretDeclaration{
					{Name: "db_password", Description: "PostgreSQL password for the application role"},
				}},
			},
			Fields: []string{"db_password", "legacy_token", "PostgreSQL password for the application role"},
		},
		{
			Name:   "config",
			Value:  ConfigReport(),
			Fields: []string{"http_port", "8080", "installation", "log_level", "release"},
		},
		{
			Name:  "config-described",
			Value: views.DescribedConfig{ConfigReport: ConfigReport()},
			Fields: []string{
				"http_port", "the port the reverse proxy listens on", "re-creates: proxy",
				"one of: debug, info, warn", "next apply",
			},
		},
		{
			Name: "releases",
			Value: []ops.ReleaseEntry{
				{Version: version("1.5.0"), Root: "/opt/demo/releases/1.5.0", Staged: true},
				{Version: version("1.4.0"), Root: "/opt/demo/releases/1.4.0"},
				{Version: version("1.3.0"), Root: "/opt/demo/releases/1.3.0", Current: true},
				{Version: version("1.2.0"), Root: "/opt/demo/releases/1.2.0", Previous: true},
			},
			Fields: []string{"1.5.0", "staged", "1.3.0", "current", "1.2.0", "previous"},
		},
		{
			Name: "release-diff",
			Value: ops.ReleaseDiff{
				From: "demo 1.3.0",
				To:   "demo 1.4.0",
				Images: []ops.Change{
					{Name: "app", Kind: ops.ChangeChanged,
						From: "registry.example/demo/app@sha256:4b1c0e5f8a2d", To: "registry.example/demo/app@sha256:9e7d3a6c1f04"},
					{Name: "worker", Kind: ops.ChangeAdded, To: "registry.example/demo/worker@sha256:1a2b3c4d5e6f"},
				},
				Parameters: []ops.Change{
					{Name: "banner", Kind: ops.ChangeAdded, To: "string, default \x1b[2Jhello"},
					{Name: "http_port", Kind: ops.ChangeChanged, From: "port, default 18080", To: "port, default 8080"},
				},
				Secrets:       []ops.Change{{Name: "smtp_password", Kind: ops.ChangeRemoved}},
				Compatibility: []ops.Change{{Name: "min_manager_version", Kind: ops.ChangeChanged, From: "0.8.0", To: "0.11.0"}},
				Tasks:         []ops.Change{{Name: "seed", Kind: ops.ChangeAdded}},
				Preflight: []ops.Change{{Name: "max-map-count", Kind: ops.ChangeChanged,
					From: `warns, 30s, hooks/preflight max-map-count: "the kernel allows enough memory maps"`,
					To:   `fatal, 30s, hooks/preflight max-map-count: "the kernel allows enough memory maps"`}},
				Profiles: []ops.Change{{Name: "external-db", Kind: ops.ChangeRemoved}},
				Boot: []ops.Change{{Name: "killswitch", Kind: ops.ChangeAdded,
					To: "before-network, continue, 30s, hooks/boot-killswitch, profiles tun"}},
				Files: []ops.Change{
					// In the byte order DiffReleases sorts by.
					//
					// A name is the bundle's to choose, and a terminal acts
					// on an escape sequence in it rather than printing it.
					{Name: "hooks/\x1b]0;owned\a", Kind: ops.ChangeAdded, To: "sha256:dd"},
					{Name: "hooks/seed", Kind: ops.ChangeAdded, To: "sha256:cc"},
					// 0x9b alone is not UTF-8, and is CSI to a terminal
					// reading 8-bit controls.
					{Name: "hooks/\x9b2J", Kind: ops.ChangeAdded, To: "sha256:ee"},
					{Name: "manifest.yaml", Kind: ops.ChangeChanged, From: "sha256:aa", To: "sha256:bb"},
				},
			},
			Fields: []string{"demo 1.3.0 -> demo 1.4.0", "sha256:9e7d3a6c1f04", "worker", "port, default 8080",
				"smtp_password", "removed", "0.11.0", "hooks/seed", "added", `"hooks/\x1b]0;owned\a"`, `"string, default \x1b[2Jhello"`, `"hooks/\x9b2J"`, "seed", "external-db", "max-map-count", "fatal, 30s",
				"killswitch", "before-network, continue, 30s, hooks/boot-killswitch, profiles tun"},
		},
		{
			Name:   "release-diff-same",
			Value:  ops.ReleaseDiff{From: "demo 1.3.0", To: "demo 1.3.0"},
			Fields: []string{"the same declarations and the same files"},
		},
		{
			// Every field of each check, and a command argument the
			// terminal would act on, quoted.
			Name: "release-show",
			Value: views.Release{
				Root:   "/var/lib/demo/releases/1.4.0",
				Digest: "sha256:5f1c3a9e7b2d4c6a8e0f1b3d5c7a9e2f4b6d8c0a1e3f5b7d9c2a4e6f8b0d1c3e",
				Manifest: domain.Manifest{
					APIVersion: "selfhost/v1alpha1",
					Metadata:   domain.Metadata{Name: "demo", Version: version("1.4.0"), Description: "Demo product"},
					Images: map[string]domain.ImageSpec{
						"app": {Ref: "registry.example/demo/app@sha256:9e7d3a6c1f04"},
					},
					Compatibility: domain.Compatibility{RollbackSafe: true, MinManagerVersion: version("0.12.0")},
					Preflight: map[string]domain.PreflightCheck{
						"max-map-count": {
							Description: "the kernel allows enough memory maps for the search index",
							Command:     []string{"hooks/preflight", "max-map-count"},
							Fatal:       true,
							Timeout:     domain.Duration(45 * time.Second),
							Remedy:      "run `sysctl -w vm.max_map_count=262144` and persist it in /etc/sysctl.d",
						},
						"db-host": {
							Description: "the external database host resolves",
							Command:     []string{"hooks/preflight", "db host", "\x1b[2J"},
						},
					},
				},
			},
			Fields: []string{"preflight", "max-map-count", "the kernel allows enough memory maps", "fatal", "45s",
				"persist it in /etc/sysctl.d", "db-host", "30s", `hooks/preflight "db host" "\x1b[2J"`},
		},
		{
			// A compressed backup beside one from before compression,
			// whose logical cell is empty, so its row reads as it
			// always did.
			Name: "backups",
			Value: []ports.BackupRef{
				{ID: "bkp_01KZP9ZZTKTQE1SS3JRZ", At: at, Size: 4_294_967_296, LogicalSize: 19_327_352_832},
				{ID: "bkp_01KZP7YYSJSPD0RR2IQY", At: at, Size: 1_048_576},
			},
			Fields: []string{"bkp_01KZP9ZZTKTQE1SS3JRZ", "4GiB", "18GiB"},
		},
		{
			// A backup holding a compressed dump and volume, the export
			// that is never compressed, a configuration file from before
			// compression, and two volumes it did not capture.
			Name: "backup-inspect",
			Value: ports.BackupManifest{
				SchemaVersion: 5, ID: "20260810T091500Z", CreatedAt: at,
				Product: "demo", InstallationID: "inst_01KZP9ZZTKTQE1SS3JRZ0000",
				ReleaseVersion: version("1.3.0"), Reason: "nightly",
				Components: []ports.ComponentRecord{
					{
						Component: ports.ComponentDatabase, Path: "database.sql.zst.age", Size: 3_904_391,
						Encryption: ports.EncryptionAge, Compression: ports.CompressionZstd, LogicalSize: logical(185_816_064),
					},
					{
						Component: ports.ComponentVolumes, Path: "volumes/pgdata.tar.zst.age", Size: 310_617_456,
						Encryption: ports.EncryptionAge, Compression: ports.CompressionZstd, LogicalSize: logical(1_128_297_472),
						Volume: &ports.VolumeRecord{Volume: "pgdata", Actual: "demo_pgdata", Consistency: ports.ConsistencyCold},
					},
					// A logical size on a record that is not compressed is
					// ignored (decision 24), so its cell stays empty.
					{
						Component: ports.ComponentConfig, Path: "config/installation.yaml.age", Size: 812,
						Encryption: ports.EncryptionAge, LogicalSize: logical(4096),
					},
					{Component: ports.ComponentExport, Path: "export.json.age", Size: 4_471, Encryption: ports.EncryptionAge},
				},
				Uncaptured: []ports.UncapturedVolume{
					{Volume: "spool", Kind: ports.VolumeKindNamed, Reason: "excluded by the release"},
					{Volume: "/srv/legacy", Kind: ports.VolumeKindBind, Reason: "a bind mount is never captured"},
				},
			},
			Fields: []string{
				"20260810T091500Z", "inst_01KZP9ZZTKTQE1SS3JRZ0000", "1.3.0",
				"database.sql.zst.age", "177.2MiB", "3.7MiB", "zstd", "pgdata", "cold",
				"export.json.age", "spool", "excluded by the release", "/srv/legacy",
			},
		},
		{
			Name: "recipients",
			Value: []ports.Recipient{
				{PublicKey: "age1qutq8nmte0t8fwd2n7qh3lqyrcazy44z2np735cxes05yau7faasgf02hl", Kind: ports.RecipientMachine},
				{PublicKey: "age14zamz0thlnq8atx3t3lanyx2hfl0tdvpphtrfyad4m6fjxcmhgpsvqu82q", Kind: ports.RecipientRecovery, Comment: "offsite safe"},
			},
			Fields: []string{"age1qutq8nmte0t8fwd2n7qh3lqyrcazy44z2np735cxes05yau7faasgf02hl", "offsite safe"},
		},
		{
			Name:   "backups-empty",
			Value:  []ports.BackupRef{},
			Fields: []string{"no backups"},
		},
		{
			Name: "rendered-secrets",
			Value: []ports.RenderedFile{
				{Name: "db_password", Path: "/run/demo/secrets/db_password", Mode: 0o400, UID: 65532, GID: 65532},
				{Name: "session_key", Path: "/run/demo/secrets/session_key", Mode: 0o440},
			},
			Fields: []string{"db_password", "/run/demo/secrets/db_password", "0400", "65532:65532"},
		},
		{
			Name: "remote-backups",
			Value: []ops.RemoteBackup{
				{
					Target: "s3://demo-backups/prod",
					Manifest: ports.BackupManifest{
						ID: "bkp_01KZP9ZZTKTQE1SS3JRZ", CreatedAt: at,
						ReleaseVersion: version("1.3.0"),
					},
				},
			},
			Fields: []string{"bkp_01KZP9ZZTKTQE1SS3JRZ", "s3://demo-backups/prod", "1.3.0"},
		},
		{
			// Read on a machine with no installation, from a target two
			// share: each row names whose it is (RFC 0062 decision 12).
			Name: "remote-backups-of-several",
			Value: []ops.RemoteBackup{
				{
					Target: "s3://fleet-backups",
					Manifest: ports.BackupManifest{
						ID: "20261128T030000Z", CreatedAt: at, ReleaseVersion: version("1.3.0"),
						Product: "demo", InstallationID: "inst_01AAAAAAAAAAAAAAAAAAAAAAAA",
					},
				},
				{
					Target: "s3://fleet-backups",
					Manifest: ports.BackupManifest{
						ID: "20261128T030000Z", CreatedAt: at, ReleaseVersion: version("1.3.0"),
						Product: "demo", InstallationID: "inst_01BBBBBBBBBBBBBBBBBBBBBBBB",
					},
				},
			},
			Fields: []string{"inst_01AAAAAAAAAAAAAAAAAAAAAAAA", "inst_01BBBBBBBBBBBBBBBBBBBBBBBB", "s3://fleet-backups"},
		},
		{
			Name: "targets",
			Value: []ops.TargetStatus{
				{URL: "file:///srv/offsite", Reachable: true, Backups: 4, Latest: "bkp_01KZP9ZZTKTQE1SS3JRZ"},
				{URL: "s3://fleet", Reachable: true, Backups: 2, PrefixOnly: true},
				{
					URL: "s3://demo-backups/prod", Reachable: false,
					// Short enough that the table shows every
					// column at the measure. A pathological
					// error is a different question, and
					// TestACellTooWideForTheMeasureIsCut... is
					// where it is asked.
					Error: "dial tcp 203.0.113.7:443: timeout",
					Hint:  "check the endpoint and the network",
				},
			},
			Fields: []string{
				"file:///srv/offsite", "s3://demo-backups/prod", "unreachable",
				"check the endpoint and the network",
				// The newest backup a target holds: TargetStatus
				// carries it and the listing dropped it, which is
				// operational data the report already had.
				"bkp_01KZP9ZZTKTQE1SS3JRZ",
			},
		},
	}
}

// CalloutReports cover the shapes the box arithmetic has to survive: a title
// wider than the body it frames, and a body of one short line.
func CalloutReports() []Report {
	return []Report{
		{
			Name: "keypair",
			Value: views.KeyPair{
				PublicKey: "age14zamz0thlnq8atx3t3lanyx2hfl0tdvpphtrfyad4m6fjxcmhgpsvqu82q",
				Path:      "/root/demo-recovery.key",
			},
			Fields:   []string{"age14zamz0thlnq8atx3t3lanyx2hfl0tdvpphtrfyad4m6fjxcmhgpsvqu82q"},
			Verbatim: true,
		},
		{
			Name: "version",
			Value: views.Version{
				Version:              "1.4.0",
				Commit:               "9ac42a3",
				Built:                "2026-08-10T17:38:58Z",
				SupportedAPIVersions: []string{"selfhost/v1alpha1"},
				ManagerRoots: []views.ManagerRoot{{
					Suite: "mldsa87", ID: "faada7f4f7dec83d",
					Fingerprint: "faada7f4f7dec83d4700087d0ad9be1b6735f436266feb38ee3efd5f09316102",
				}},
			},
			Fields: []string{"1.4.0", "9ac42a3", "selfhost/v1alpha1",
				"faada7f4f7dec83d4700087d0ad9be1b6735f436266feb38ee3efd5f09316102"},
		},
		{
			Name: "version-check",
			Value: views.Version{
				Version:              "0.11.0",
				Commit:               "9ac42a3",
				Built:                "2026-08-10T17:38:58Z",
				SupportedAPIVersions: []string{"selfhost/v1alpha1"},
				Check: &ops.ManagerCheck{
					Running: "0.11.0", Newest: "0.12.0",
					URL:      "https://github.com/morzecrew/morzer/releases/tag/v0.12.0",
					Outdated: true,
					Upgrade:  "install.sh --version 0.12.0 --require-signature --dir /usr/local/bin",
				},
			},
			Fields: []string{"0.12.0", "no longer supported", "--dir /usr/local/bin"},
		},
		{
			Name: "self-update",
			Value: ops.ManagerUpdate{
				Path: "/usr/local/bin/morzer", From: "0.12.0", To: "0.13.0", Updated: true,
				URL:           "https://github.com/morzecrew/morzer/releases/tag/v0.13.0",
				Installations: []string{"demo", "wiki"},
				Warnings: []string{"wiki's units run /opt/morzer/bin/morzer, not /usr/local/bin/morzer, " +
					"and stay on it; update that copy with `/opt/morzer/bin/morzer self-update`"},
			},
			Fields: []string{"0.12.0 -> 0.13.0", "/usr/local/bin/morzer", "demo, wiki", "/opt/morzer/bin/morzer"},
		},
	}
}

func DoctorReports() []Report {
	check := func(category, id, desc string, status events.CheckStatus, message, remedy string) events.CheckResult {
		return events.CheckResult{
			ID: id, Category: category, Description: desc,
			Status: status, Message: message, Remedy: remedy,
			Duration: time.Millisecond,
		}
	}

	clean := ops.DoctorReport{Results: []events.CheckResult{
		check("configuration", "config.installation", "installation configuration is valid", events.CheckOK, "demo (inst_01KZ)", ""),
		check("configuration", "config.parameters", "every declared parameter has a value", events.CheckOK, "9 parameters", ""),
		check("storage", "storage.disk", "enough free disk space", events.CheckOK, "41 GiB free", ""),
		check("storage", "storage.dirs", "the managed directories exist", events.CheckOK, "", ""),
		check("tools", "tools.docker", "docker is available", events.CheckOK, "28.1.1", ""),
	}}
	clean.Summary.OK = len(clean.Results)

	// The report the density rule exists for: most groups fine, two with
	// something to say, and a message long enough to prove it goes beneath
	// its check rather than beside it.
	mixed := ops.DoctorReport{
		Results: []events.CheckResult{
			check("configuration", "config.installation", "installation configuration is valid", events.CheckOK, "demo (inst_01KZ)", ""),
			check("configuration", "config.parameters", "every declared parameter has a value", events.CheckOK, "9 parameters", ""),
			check("storage", "storage.disk", "enough free disk space", events.CheckOK, "41 GiB free", ""),
			check("network", "network.registry", "the container registry is reachable",
				events.CheckWarn,
				"cannot reach registry.example/demo/app: dial tcp 203.0.113.7:443: i/o timeout",
				"check the machine's outbound network, or run `morzer update --bundle` from a copy"),
			check("runtime", "runtime.images", "release images are available offline",
				events.CheckFail,
				"2 of 2 images referenced by the release are not present locally",
				"run `morzer release ingest <bundle>` on this machine"),
			check("runtime", "runtime.services", "all services are running", events.CheckOK, "2 running", ""),
			check("tools", "tools.docker", "docker is available", events.CheckOK, "28.1.1", ""),
		},
		SupportURL: "https://support.example/demo",
	}
	mixed.Summary.OK, mixed.Summary.Warn, mixed.Summary.Fail = 5, 1, 1
	mixed.Worst = events.CheckFail

	return []Report{
		{
			Name:   "doctor-clean",
			Value:  clean,
			Fields: []string{"configuration", "storage", "tools", "5 ok"},
		},
		{
			Name:  "doctor-mixed",
			Value: mixed,
			Fields: []string{
				"network", "registry.example", "i/o timeout", "runtime",
				"release ingest", "5 ok", "1 warning", "1 failed", "support.example",
			},
		},
		{
			Name:   "doctor-verbose",
			Value:  views.Verbose{DoctorReport: mixed},
			Fields: []string{"enough free disk space", "41 GiB free", "docker is available"},
		},
	}
}

// MachineReports are the listing RFC 0020 adds.
//
// The three shapes it has to survive, in one machine: an installation running
// normally, a sandbox that has never had a release installed, and one whose
// state will not load -- which is the row that must be present rather than
// tidied away, because the moment it breaks is the moment somebody is looking
// for it.
func MachineReports() []Report {
	five, none := 5, 0

	entries := []ops.InstallationEntry{
		{
			Product: "demo", InstallationID: "inst_01K2Z9QW8ERT6YH3VXNBM5CDFG", Path: "/etc/demo",
			SchemaVersion: 5, Release: version("1.4.0"), Units: &five,
		},
		{
			Product: "sandbox", InstallationID: "inst_01K2ZA4M7XDJ3Q8VTNB2RW6HSE", Path: "/etc/sandbox",
			SchemaVersion: 5, Mode: domain.ModeDev, Units: &none,
		},
		{
			// A unit count nobody could read, beside a state that
			// loaded fine: the two failures are independent, and
			// the table has to be able to say so on one row.
			Product: "staging", InstallationID: "inst_01K2ZB0C3RFY5N7KQWMT9VJ2DA", Path: "/etc/staging",
			SchemaVersion: 5, Release: version("1.3.0"),
		},
		{
			Product: "legacy", Path: "/etc/legacy", Units: &five,
			Problem: "installation state at /var/lib/legacy/manager/installation.json " +
				"is invalid: installation was written by a newer manager " +
				"(schema 9, this manager reads 5)",
		},
		{
			// A directory discovery could not open. On a real host
			// most of these belong to somebody else, so it is a
			// warning rather than a failure and is not counted.
			Product: "credstore", Path: "/etc/credstore", Skipped: true,
			Problem: "cannot be read by this process, so it is not counted as an " +
				"installation; re-run as root if it is one",
		},
	}

	// The same machine with --status. The timeout is on a *readable*
	// installation, because that is the only kind that gets as far as asking
	// the runtime: a row with a Problem returns before the query, so a
	// fixture carrying both would pin an output the code cannot produce.
	withServices := views.WithServices{
		entries[0], entries[1], entries[2], entries[3], entries[4],
	}
	withServices[0].Services = &ops.ServiceCounts{Running: 3, Total: 3}
	withServices[1].Services = &ops.ServiceCounts{Running: 1, Total: 4}
	withServices[2].ServicesProblem = "timed out after 5s"

	return []Report{
		{
			Name:  "installations",
			Value: entries,
			Fields: []string{
				"demo", "1.4.0", "inst_01K2Z9QW8ERT6YH3VXNBM5CDFG", "sandbox", "dev", "staging", "unknown",
				"legacy", "unreadable", "newer manager",
				"credstore", "not counted",
			},
		},
		{
			Name:   "installations-status",
			Value:  withServices,
			Fields: []string{"3/3", "1/4", "unknown", "timed out after 5s", "without the deployment lock"},
		},
		{
			Name:   "installations-empty",
			Value:  []ops.InstallationEntry{},
			Fields: []string{"no installations"},
		},
	}
}

// InspectReports are `ps` and `stats`: what the deployment is running, and
// what it is using.
func InspectReports() []Report {
	services := []ports.ServiceState{
		{
			Name: "app", Container: "demo-app-1", State: "running",
			Health: ports.HealthHealthy,
			Image:  "ghcr.io/demo/app@sha256:" + strings.Repeat("8a", 32),
			Status: "Up 3 hours",
		},
		{
			// A second replica of the same service. Two rows with
			// one name is exactly why the container is a column.
			Name: "app", Container: "demo-app-2", State: "running",
			Health: ports.HealthStarting,
			Image:  "ghcr.io/demo/app@sha256:" + strings.Repeat("8a", 32),
			Status: "Up 12 seconds (health: starting)",
		},
		{
			// No healthcheck declared, which is not a verdict: the
			// column says so with a dash rather than with "none".
			Name: "db", Container: "demo-db-1", State: "running",
			Health: ports.HealthNone,
			Image:  "postgres@sha256:" + strings.Repeat("1f", 32),
			Status: "Up 3 hours",
		},
		{
			// Running and unhealthy, which is the state with the most
			// to get wrong: the container is up, so the runtime's own
			// word for it is `running`, and the marker beside it has
			// to say the opposite. Nothing else in these fixtures
			// makes the marker and the state column disagree.
			Name: "cache", Container: "demo-cache-1", State: "running",
			Health: ports.HealthUnhealthy,
			Image:  "redis@sha256:" + strings.Repeat("7b", 32),
			Status: "Up 20 minutes (unhealthy)",
		},
		{
			Name: "worker", Container: "demo-worker-1", State: "exited",
			Health: ports.HealthNone, ExitCode: 1,
			Image:  "ghcr.io/demo/worker@sha256:" + strings.Repeat("c3", 32),
			Status: "Exited (1) 2 minutes ago",
		},
	}

	rx, tx := int64(1_200), int64(3_400)
	blockIn, blockOut := int64(8_192), int64(0)
	stats := []ports.ServiceStats{
		{
			Service: "app", Container: "demo-app-1", Replica: 1,
			CPUPercent: 12.34, MemoryBytes: 67 << 20, MemoryLimit: 512 << 20,
			NetRxBytes: &rx, NetTxBytes: &tx,
			BlockRead: &blockIn, BlockWrite: &blockOut,
		},
		{
			Service: "app", Container: "demo-app-2", Replica: 2,
			CPUPercent: 0.5, MemoryBytes: 32 << 20, MemoryLimit: 512 << 20,
			NetRxBytes: &blockOut, NetTxBytes: &blockOut,
			BlockRead: &blockOut, BlockWrite: &blockOut,
		},
		{
			// A host that does not account for block IO -- a
			// rootless daemon, which is an ordinary configuration.
			// The cell is a dash, never a zero.
			Service: "db", Container: "demo-db-1", Replica: 1,
			CPUPercent: 3.1, MemoryBytes: 128 << 20,
			NetRxBytes: &rx, NetTxBytes: &tx,
		},
	}

	return []Report{
		{
			Name:  "services",
			Value: services,
			Fields: []string{
				"app", "demo-app-1", "demo-app-2", "running", "healthy",
				"db", "cache", "unhealthy", "worker", "exited", "Exited (1)",
			},
		},
		{
			Name:   "services-empty",
			Value:  []ports.ServiceState{},
			Fields: []string{"nothing is running"},
		},
		{
			Name:  "stats",
			Value: stats,
			Fields: []string{
				"app", "demo-app-1", "12.34%", "db", "total",
			},
		},
		{
			Name:   "stats-empty",
			Value:  []ports.ServiceStats{},
			Fields: []string{"nothing is running"},
		},
		{
			// One block of a `--watch` outside a terminal. The stamp
			// is what makes a file of twenty of these a time series.
			Name: "stats-sample",
			Value: views.Sample{
				At:    time.Date(2026, 8, 11, 9, 15, 22, 0, time.UTC),
				Stats: stats,
			},
			Fields: []string{"09:15:22", "demo-app-1", "total"},
		},
	}
}

// ConfigReport is a release's parameters with one of each detail line: a
// description, a choice of values, the services a change re-creates, and none.
func ConfigReport() ops.ConfigReport {
	return ops.ConfigReport{
		Product: "demo",
		Release: "1.2.0",
		Parameters: []ops.ConfigEntry{
			{
				Name: "http_port", Type: "port", Value: "8080", Source: "installation",
				Description: "the port the reverse proxy listens on", Services: []string{"proxy"},
			},
			{
				Name: "log_level", Type: "enum", Value: "info", Source: "release",
				Description: "how much the application logs", Values: []string{"debug", "info", "warn"},
			},
		},
	}
}
