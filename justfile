# morzer — build, test and release recipes.
#
# Run `just` with no arguments to list everything.

set quiet
set shell := ["bash", "-cu"]

binary  := "morzer"
cmd     := "./cmd/morzer"
dist    := "dist"

version := `git describe --tags --always --dirty 2>/dev/null || echo dev`
commit  := `git rev-parse --short HEAD 2>/dev/null || echo unknown`
date    := `date -u +%Y-%m-%dT%H:%M:%SZ`

ldflags := "-s -w -X main.version=" + version + " -X main.commit=" + commit + " -X main.date=" + date

# The documentation site is built by zensical, a Python tool, run through `uvx`
# so this Go repository does not acquire a Python project for one generator.
#
# Both pins are exact. An unpinned generator turns an unrelated upstream release
# into a broken deploy on an untouched branch, and `mike` is here as squidfunk's
# zensical-aware fork -- upstream mike drives mkdocs and cannot build a
# zensical.toml site at all. A git dependency is pinned by commit, never by
# branch: a branch is arbitrary code execution at whatever time CI happens to
# run.
zensical := "0.0.52"
mike     := "mike @ git+https://github.com/squidfunk/mike@2d4ad799442f4592db8ad53b179bfb33db8c69ac"

export CGO_ENABLED := "0"

# List the available recipes.
default:
    @just --list --unsorted

# -trimpath and CGO_ENABLED=0 above are reproducibility requirements: the
# binary must be a single static file with no runtime dependency on the build
# machine's libc.

# Compile the binary for the host platform.
build:
    go build -trimpath -ldflags "{{ldflags}}" -o {{binary}} {{cmd}}

# Cross-compile for the supported targets, with checksums.
build-all:
    mkdir -p {{dist}}
    GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "{{ldflags}}" -o {{dist}}/{{binary}}-linux-amd64 {{cmd}}
    GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "{{ldflags}}" -o {{dist}}/{{binary}}-linux-arm64 {{cmd}}
    cd {{dist}} && sha256sum {{binary}}-linux-* > SHA256SUMS

# Run the full test suite.
test *args:
    go test {{args}} ./...

# Every adapter runs the same tests against the same suite, so this is the
# recipe to run after writing a new one.

# Run only the shared port contract suites.
contract:
    go test -v ./test/suite/ -run Contract

# A skipped real-adapter suite means the production adapter was never exercised
# and the fake carried the run alone. That is the failure this recipe exists to
# catch, so absence of a skip is asserted rather than assumed.
#
# The recovery scenario is in scope for the same reason: it is the only proof
# that an offline key can rebuild a machine, it needs sops to be that proof, and
# a run where it quietly skipped would be a run that verified nothing about the
# safeguard `init` insists on.

# Run the contract suites and the recovery scenario, failing if any skipped.
contract-strict:
    #!/usr/bin/env bash
    set -euo pipefail
    out=$(mktemp)
    trap 'rm -f "$out"' EXIT
    go test ./test/suite/ -run 'Contract|Recovery|Import|Backups|Resume' -v 2>&1 | tee "$out"
    if grep -q -- '--- SKIP' "$out"; then
        echo >&2
        echo "error: a suite that needs a real adapter skipped, so it went unexercised." >&2
        echo "       install the missing tool (sops) and re-run." >&2
        exit 1
    fi

# The engine publishes events from step goroutines while presenters consume
# them, so this is the recipe that actually exercises the bus.

# Run under the race detector.
test-race:
    CGO_ENABLED=1 go test -race ./...

# The suites behind the `docker` build tag start real containers: Compose
# projects, Caddy, Redis, Postgres and a registry. They answer the question a
# fake cannot -- whether what comes back is what the adapter thinks it is.
#
# Separate from `test` on purpose, so a contributor without Docker still has a
# fast loop. Once the tag is set a missing daemon is a failure rather than a
# skip: having opted in, a run that exercised nothing has to say so.

# -p 1 because every package here shares one Docker daemon. Go runs packages in
# parallel by default, and `clitest` reaches Docker without looking like it does
# -- `secret rotate` shells out to `docker compose restart` -- so a container
# suite saturating the daemon makes it fail with "cannot restart services".
# Serialising costs the difference between the longest suite and their sum,
# which is seconds; the flake it removes costs a re-run.

# Run the suites that need real containers. Needs docker.
test-docker *args:
    go test -tags docker -p 1 -timeout 25m {{args}} ./test/...

# Not run in CI: no lane for it has been watched go red (RFC 0023 §12).
# Run the Quadlet suites against this user's rootless Podman. Needs podman.
test-podman *args:
    go test -tags podman -p 1 -timeout 25m {{args}} ./test/suite/

# Run the launchd runtime against this Mac's real LaunchDaemons, as root (RFC
# 0074 row 83). Built as you, so the build cache stays yours, and run with sudo:
# it creates and deletes users, groups and daemons of installations of its own.
test-launchd *args:
    go test -c -tags launchd -o "${TMPDIR:-/tmp}/morzer-launchd.test" ./test/launchd/
    sudo "${TMPDIR:-/tmp}/morzer-launchd.test" -test.v -test.timeout 20m {{args}}

# Same, with coverage, for the union.
test-docker-cover:
    go test -tags docker -p 1 -timeout 25m -coverpkg=./internal/... \
        -coverprofile=docker.out -covermode=atomic ./test/...
    go tool cover -func=docker.out | tail -1

# -coverpkg attributes coverage to the package whose statements ran, not the
# package whose test ran. Without it the integration suite gets no credit for
# exercising ops and the adapters, and the total reads 8.7% instead of 45%.

# Run the tests with coverage and print the total.
test-cover:
    go test -coverpkg=./internal/... -coverprofile=coverage.out -covermode=atomic ./...
    go tool cover -func=coverage.out | tail -1

# `go test` only. The acceptance suite drives the built binary, so what it
# exercises hardest does not appear here -- use `coverage-union` for the whole
# picture.

# Fail when `go test` coverage drops below the floor.
coverage-gate floor="84": test-cover
    .github/scripts/coverage-floor.sh coverage.out {{floor}}

# The main package has to be instrumented too: with -coverpkg=./internal/...
# alone nothing registers the meta-data and the run produces no profile at all.

# Run the acceptance scenario against a coverage-instrumented binary.
acceptance-cover:
    #!/usr/bin/env bash
    set -euo pipefail
    rm -rf {{dist}}/covdata acceptance.profile
    mkdir -p {{dist}}/covdata
    go build -cover -coverpkg=./internal/...,./cmd/... -o {{dist}}/morzer-cover {{cmd}}
    MORZER="$PWD/{{dist}}/morzer-cover" GOCOVERDIR="$PWD/{{dist}}/covdata" \
        .github/scripts/acceptance.sh
    go tool covdata textfmt -i={{dist}}/covdata -o acceptance.profile
    go tool cover -func=acceptance.profile | tail -1

# The union of every profile: `go test`, the container suites, and the
# acceptance run driving the built binary. No one of them describes what is
# tested -- measured on one tree, 84.6%, 66.4% and 47.2% gave 86.1% together.

# Fail when coverage across every suite drops below the floor. Needs Docker.
coverage-union floor="86": test-cover test-docker-cover acceptance-cover
    go run ./tools/covmerge union.out coverage.out docker.out acceptance.profile
    .github/scripts/coverage-floor.sh union.out {{floor}}

# Open the coverage report in a browser.
cover-html: test-cover
    go tool cover -html=coverage.out

# go vet.
vet:
    go vet ./...

# The tree still type-checks for macOS.
#
# RFC 0029 decision 3: without this the gap returns and `install.sh`'s advice
# becomes false again, which is exactly how it got here -- the message told
# people to build from source for as long as the tree did not compile for
# darwin, and nothing noticed because nothing asked.
#
# **Both architectures**, because site 1 was a field whose *width* differs
# (`Statfs_t.Bsize`), and a single-arch gate is blind to that whole class.
#
# **vet and not only build**, which is one step beyond what decision 3
# specified, and the reason is what the wider gate found: §3.1 counted six
# sites by what `go build ./...` reaches, and test files are invisible to it.
# Two more were waiting there -- the pty harness in `internal/cli` -- so a
# developer on a Mac would have built the binary and then had `go test` fail on
# the second command they ran. `go vet` type-checks test files; `go build` does
# not.
#
# CGO off, because a Linux box has no darwin C toolchain and this is a
# type-check rather than a link.
darwin-check:
    #!/usr/bin/env sh
    set -e
    for arch in amd64 arm64; do
        printf 'darwin/%s: ' "$arch"
        GOOS=darwin GOARCH="$arch" CGO_ENABLED=0 go build ./...
        GOOS=darwin GOARCH="$arch" CGO_ENABLED=0 go vet ./...
        echo 'builds and vets'
    done

# golangci-lint, including the depguard layering rules.
lint:
    #!/usr/bin/env sh
    if ! command -v golangci-lint >/dev/null 2>&1; then
        echo "golangci-lint is not installed:"
        echo "  go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest"
        exit 1
    fi
    golangci-lint run

# shellcheck, with `sh` as the dialect.
#
# The dialect is the point rather than a detail: install.sh runs on a freshly
# provisioned box where /bin/sh may be dash or busybox, so a bashism fails on
# exactly the machine it exists for. Checking it as bash would accept the one
# class of defect that matters here.
#
# The CI scripts are checked too, at whatever dialect their shebang declares --
# `acceptance.sh` is bash on purpose and would be wrong to check as sh.
shellcheck:
    #!/usr/bin/env sh
    if ! command -v shellcheck >/dev/null 2>&1; then
        echo "shellcheck is not installed:"
        echo "  apt install shellcheck / apk add shellcheck / brew install shellcheck"
        exit 1
    fi
    shellcheck --shell=sh install.sh
    # The setup action's script: a job container's /bin/sh may be dash too.
    shellcheck --shell=sh actions/*/*.sh
    shellcheck .github/scripts/*.sh
    # Spikes are committed so their measurements can be re-run, which
    # makes them scripts this repository ships rather than scratch.
    shellcheck spikes/*/*.sh
    # The kill switch the native services page shows a vendor to copy.
    shellcheck --shell=sh testdata/bundle-launchd/native/killswitch

# Format the tree.
fmt:
    gofmt -w .

# Fail when anything is unformatted.
fmt-check:
    #!/usr/bin/env sh
    unformatted=$(gofmt -l .)
    if [ -n "$unformatted" ]; then
        echo "these files are not formatted:"
        echo "$unformatted"
        exit 1
    fi

# Tidy and verify the module graph.
tidy:
    go mod tidy
    go mod verify

# Formatting, vet, the boundary check and the tests. Not everything CI runs.
#
# `runtime-check` earns its place here rather than only in `ci` because what it
# reports is an architectural boundary having moved, and the fix is a rename or
# a design decision -- not the sort of thing anybody wants to discover after the
# push. It costs milliseconds and needs nothing installed.
#
# `docs-check` needs nothing installed either and is deliberately still out:
# it fails on a documented surface that has not been written yet, which is
# work-in-progress rather than a mistake, and failing the inner loop on it
# would train people to skip the inner loop.
check: fmt-check vet runtime-check test

# `check` deliberately omits lint and the strict contract run so it works
# without golangci-lint or sops installed. This recipe is the exact-parity one:
# if it passes, CI passes.

# Run exactly what CI runs. Needs golangci-lint and sops.
ci: fmt-check vet darwin-check lint shellcheck runtime-check docs-check log-check contract-strict test-race coverage-gate

# Exercises the real binary against the example bundle without touching /etc,
# which is what the hidden --root flag exists for.

# Initialise a throwaway installation under ./tmp and show it off.
demo: build
    #!/usr/bin/env sh
    set -e
    rm -rf tmp/demo tmp/keys
    mkdir -p tmp/keys

    printf '\n\033[1m== generating an offline recovery key ==\033[0m\n'
    recovery=$(./{{binary}} secret recipients generate-recovery-key tmp/keys/recovery.key)
    echo "recovery recipient: $recovery"

    printf '\n\033[1m== init ==\033[0m\n'
    ./{{binary}} --root tmp/demo init \
        --release ./testdata/bundle \
        --profile embedded \
        --domain demo.example \
        --recovery-recipient "$recovery" \
        --install-units=false

    printf '\n\033[1m== status ==\033[0m\n'
    ./{{binary}} --root tmp/demo status

    printf '\n\033[1m== doctor ==\033[0m\n'
    ./{{binary}} --root tmp/demo doctor || true

    printf '\n\033[1m== secret list ==\033[0m\n'
    ./{{binary}} --root tmp/demo secret list

    printf '\ninstallation is under ./tmp/demo — poke at it with:\n'
    printf '  ./{{binary}} --root tmp/demo <command>\n'

# Show what `apply` would do, without doing it.
demo-plan: demo
    @printf '\n\033[1m== apply --dry-run ==\033[0m\n'
    ./{{binary}} --root tmp/demo apply --dry-run

# Show the machine-readable output contract.
demo-json: demo
    @printf '\n\033[1m== status --json ==\033[0m\n'
    ./{{binary}} --root tmp/demo status --json
    @printf '\n\033[1m== doctor --json (summary) ==\033[0m\n'
    ./{{binary}} --root tmp/demo doctor --json | jq '{ok, exit_code, worst: .data.worst, summary: .data.summary}'

# Validate the example release bundle.
verify-bundle:
    ./{{binary}} release verify ./testdata/bundle

# Everything else runs against fakes in milliseconds, which is the right default
# and has one blind spot: nothing proves the manager works when Docker is
# Docker. This is the run that does -- real Compose, real containers, real
# health checks, real sops -- and it takes about forty seconds.

# Run the full lifecycle against real Docker. Needs docker, sops and jq.
acceptance: build
    .github/scripts/acceptance.sh

# The same lifecycle on the quadlet runtime, as the user, on rootless Podman.
# Needs podman, a systemd manager of your own, sops and jq.
acceptance-podman: build
    .github/scripts/acceptance-podman.sh

# The release PR commits a run on a Mac, and the release builds its darwin
# archive only beside it (RFC 0055 decisions 9 and 20). So only a run that
# passes writes the record, and only from a tree with nothing uncommitted,
# since the record names the commit it ran at (logs/macos-host.md). It runs in
# two phases around a restart: the first runs the scenario and leaves an
# installation whose jobs launchd runs, and `--after-reboot`, after a restart
# and a login, checks what the boot did with it before the record is written.

# Run the acceptance on this Mac, then again with --after-reboot after a restart.
acceptance-record *args:
    #!/usr/bin/env bash
    set -euo pipefail
    set -- {{args}}
    phase=1
    if [ "${1:-}" = --after-reboot ]; then phase=2; shift; fi
    [ $# = 1 ] || { echo "usage: just acceptance-record [--after-reboot] <version>"; exit 1; }
    version=$1
    [ "$(uname -s)" = Darwin ] || { echo "the record is of a run on a Mac"; exit 1; }
    [ -z "$(git status --porcelain)" ] || { echo "commit first: the record names the commit it ran at"; exit 1; }
    # Stamped with the version it records, as the tag's build will be: the run
    # comes before the tag, and on a Mac the bundles' floor is that release.
    "{{just_executable()}}" --justfile "{{justfile()}}" version="${version}" build
    reboot=/private/var/morzer-acceptance-reboot
    record=".github/macos-acceptance/v${version}.txt"
    run="$(mktemp)"
    trap 'rm -f "$run"' EXIT
    # The caller's PATH, which sudo replaces where sudoers sets secure_path:
    # Homebrew's sops and jq are on it, and root's may not have them.
    if [ "$phase" = 1 ]; then
        {
            echo "morzer ${version}, the acceptance run on macOS"
            echo "commit $(git rev-parse HEAD)"
            sw_vers
            docker version --format 'engine {{{{.Server.Platform.Name}}, server {{{{.Server.Version}}'
            echo
        } >"$run"
        sudo env PATH="$PATH" ACCEPTANCE_REBOOT_DIR="$reboot" .github/scripts/acceptance.sh 2>&1 | tee -a "$run"
        sudo cp "$run" "$reboot/phase1.txt"
        echo "the first phase passed; restart this Mac, log in, then run: just acceptance-record --after-reboot ${version}"
        exit 0
    fi
    sudo test -f "$reboot/phase1.txt" ||
        { echo "no first phase in ${reboot}: run just acceptance-record ${version} first"; exit 1; }
    sudo cat "$reboot/phase1.txt" >"$run"
    [ "$(head -1 "$run")" = "morzer ${version}, the acceptance run on macOS" ] ||
        { echo "the first phase was for another version: $(head -1 "$run")"; exit 1; }
    grep -qx "commit $(git rev-parse HEAD)" "$run" ||
        { echo "the first phase ran at another commit: $(grep '^commit ' "$run")"; exit 1; }
    printf '\n== after the restart ==\n' >>"$run"
    sudo env PATH="$PATH" ACCEPTANCE_REBOOT_DIR="$reboot" .github/scripts/acceptance-reboot.sh 2>&1 | tee -a "$run"
    mkdir -p .github/macos-acceptance
    cp "$run" "$record"
    echo "recorded ${record}; commit it in the release PR"

# A bundle author validates against the published schema in their own CI,
# without running the manager. It is generated from the types that enforce the
# contract, so it cannot drift -- a test fails when the checked-in copy is stale.

# Regenerate the JSON Schemas in schemas/.
schemas:
    go run ./tools/schemagen

# Build a release exactly as the tag pipeline would, without publishing.
release-dry-run:
    #!/usr/bin/env sh
    if ! command -v goreleaser >/dev/null 2>&1; then
        echo "goreleaser is not installed:"
        echo "  go install github.com/goreleaser/goreleaser/v2@latest"
        exit 1
    fi
    goreleaser check
    goreleaser release --snapshot --clean --skip=sign

# The recovery path is the one an operator runs when everything else has already
# gone wrong, so it is worth being able to watch it work on a normal day.

# Rebuild a deleted installation from an export and an offline key.
demo-recovery: build
    #!/usr/bin/env sh
    set -e
    rm -rf tmp/recovery
    mkdir -p tmp/recovery/keys

    printf '\n\033[1m== an offline recovery key, kept away from both machines ==\033[0m\n'
    recovery=$(./{{binary}} secret recipients generate-recovery-key tmp/recovery/keys/recovery.key)
    echo "recovery recipient: $recovery"

    printf '\n\033[1m== machine A: init ==\033[0m\n'
    ./{{binary}} --root tmp/recovery/a init \
        --release ./testdata/bundle \
        --profile embedded \
        --domain demo.example \
        --recovery-recipient "$recovery" \
        --install-units=false

    printf '\n\033[1m== machine A: secrets ==\033[0m\n'
    ./{{binary}} --root tmp/recovery/a secret list

    printf '\n\033[1m== machine A: export ==\033[0m\n'
    ./{{binary}} --root tmp/recovery/a installation export tmp/recovery/demo.export.yaml

    printf '\n\033[1m== machine A is destroyed ==\033[0m\n'
    rm -rf tmp/recovery/a
    echo "gone: tmp/recovery/a"

    printf '\n\033[1m== machine B: import ==\033[0m\n'
    ./{{binary}} --root tmp/recovery/b installation import tmp/recovery/demo.export.yaml \
        --identity tmp/recovery/keys/recovery.key \
        --install-units=false

    printf '\n\033[1m== machine B: the same secrets, read with B'"'"'s own key ==\033[0m\n'
    ./{{binary}} --root tmp/recovery/b secret list
    printf '\nthe fingerprints above match machine A'"'"'s. The key that read them does not.\n'

    printf '\n\033[1m== machine B: recipients ==\033[0m\n'
    ./{{binary}} --root tmp/recovery/b secret recipients list

# Serve the documentation site with live reload.
[working-directory("pages")]
serve-docs:
    uvx --from zensical=={{zensical}} zensical serve

# Build the documentation site into pages/site.
#
# --strict because without it a broken cross-reference is a line of build output
# and an exit code of 0: a link into a heading that no longer exists rode a green
# CI run into the published site, where the only way to find it was to click it.
[working-directory("pages")]
build-docs:
    uvx --from zensical=={{zensical}} zensical build --strict

# Documentation drift is a build failure, not a discovery. The checker reads the
# command tree, the manifest schema and the hook ABI out of the source, so a new
# command or a new manifest field fails until some page mentions it.

# Check the docs against the code: links, nav, contracts, commands.
docs-check:
    go run ./tools/docscheck

# Every divergence log is checked, unless it says it predates the format.
#
# Default-gated on purpose. The first version of this keyed off the presence of
# `tasks/<id>.json`, which made checking opt-in: a log nobody remembered to
# declare was silently ungated, and the failure failed open. It also declared
# nothing the checker uses -- a task file without `paths` buys exactly what
# having no task file buys -- so it was ceremony standing in for a gate.
#
# The exclusion now lives in the file it applies to. Waves 25-35 and the 0.3.0
# release carry entries in the prose they were written in, and their
# `Drift count: still 0` lines are not this format's; the checker would fail on
# records nobody is allowed to edit. Each one says so at its head, and that
# sentence is what this skips on.
#
# `tasks/<id>.json` is still passed when one exists. It is the skill's optional
# half: it declares the paths a LOCKED decision governs, so a diff touching one
# with no entry citing that decision is the silence worth catching. Worth
# writing when a wave has a lock worth watching, and not before.
#
# `since`, a commit, narrows the check to the logs changed between it and HEAD,
# which is what CI passes. An entry's evidence is checked against today's tree,
# and the log is append-only: a pull request that deletes or shortens a file an
# old entry cites would fail on a record it may not edit. A change to the log
# itself is what this exists to catch -- a merge that interleaves two branches'
# entries, as #691's did (#693) -- and that change is in the diff. A log the
# range deletes fails, since nothing else would report it. `since` is also the
# base a task file's silence check diffs against. Empty or all zeros, as on a
# tag or a new branch, checks every log.

# Check every divergence log that does not declare itself pre-format.
log-check base="origin/main" $since="":
    #!/usr/bin/env sh
    set -eu
    checker=.agents/skills/flag-dont-flip/scripts/log_check.py
    case "$since" in *[!0]*) ;; *) since="" ;; esac
    status=0
    if [ -n "$since" ]; then
        logs=$(git diff --name-only --diff-filter=d "$since" HEAD -- 'logs/*.md')
        gone=$(git diff --name-only --diff-filter=D "$since" HEAD -- 'logs/*.md')
    else
        logs=$(ls logs/*.md 2>/dev/null || true)
        gone=""
    fi
    # One path per line, unexpanded: a name with a space in it is one log.
    IFS='
    '
    set -f
    for log in $gone; do
        echo "log-check: ${log} was deleted, and a log is append-only"
        status=1
    done
    # Anchored, and only in the header. Matching the sentence anywhere in the
    # file let a current-format log opt itself out by *quoting* it -- in a
    # claim, in evidence, in prose about the migration -- and a log that skips
    # itself is checked by nothing at all. Found in review; reproduced by a log
    # whose `claim` quoted the sentence, which the unanchored form skipped while
    # reporting OK.
    marker='^> \*\*Migrated from `rfcs/EXECUTION-LOG.md`, verbatim\.\*\*'
    [ -d logs ] || { echo "log-check: no logs/ yet, nothing to check"; exit "$status"; }
    checked=0
    skipped=0
    for log in $logs; do
        [ -e "$log" ] || continue
        if head -n 12 "$log" | grep -qE "$marker"; then
            skipped=$((skipped + 1))
            continue
        fi
        id=$(basename "$log" .md)
        set -- --log "$log" --root .
        if [ -f "tasks/${id}.json" ]; then
            set -- "$@" --task "tasks/${id}.json" --base "${since:-{{base}}}"
        elif [ -f "tasks/${id}.yaml" ]; then
            set -- "$@" --task "tasks/${id}.yaml" --base "${since:-{{base}}}"
        fi
        python3 "$checker" "$@" || status=1
        checked=$((checked + 1))
    done
    # Say what was not checked. "OK" over a directory where most of the files
    # were skipped reads as coverage it does not have, and the skipped ones are
    # exactly the records that cannot be fixed if they are ever wrong.
    echo "log-check: ${checked} log(s) checked, ${skipped} skipped as pre-format"
    exit $status

# depguard enforces the layering as *imports*, which is a real guarantee and a
# different one: a ports file whose exported API is the Compose interpolation
# contract imports nothing at all. This is the vocabulary half — RFC 0023 P1.

# Check that no layer above internal/adapters names a runtime or branches on one.
runtime-check:
    go run ./tools/runtimecheck

# Print the leak inventory as a table: every mention, its class, and its exit.
runtime-inventory:
    go run ./tools/runtimecheck -list

# Regenerate the command index page from the cobra tree.
#
# The same binary docs-check runs, so the page and the coverage check walk one
# tree: two tools would be two walks, and the day they disagreed the index would
# be missing exactly the command nothing had noticed was undocumented. Commit the
# result; docs-check fails on drift.
docs-index:
    go run ./tools/docscheck -write-index

# Publish the site to the gh-pages branch under `version`, optionally moving an
# alias onto it. Pushes; intended for CI. `just build-docs` is the local one.
[working-directory("pages")]
deploy-docs version alias="":
    uvx --from "{{mike}}" --with zensical=={{zensical}} mike deploy \
        --push --branch gh-pages --update-aliases {{version}} {{alias}}

# Point the site root at a version. `latest` after a release; never `dev`.
[working-directory("pages")]
default-docs version:
    uvx --from "{{mike}}" --with zensical=={{zensical}} mike set-default \
        --push --branch gh-pages {{version}}

# Remove build artifacts, the demo installation and the built site.
clean:
    rm -rf {{binary}} {{dist}} coverage.out tmp pages/site pages/.cache
