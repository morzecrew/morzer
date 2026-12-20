#!/usr/bin/env bash
# Refuse to build an archive beside an acceptance record that tested other code.
#
# A record's second line is `commit <sha>`, the commit the acceptance run
# tested. The record is committed after that run and the release PR is
# squash-merged, so the tag is never that commit; what has to match is the
# tree. Apart from the records themselves, the tagged tree must be the tree
# the run tested, or the archive ships code its record does not describe.
#
# Usage: acceptance-record-matches-tag.sh <record>   (tag: $GITHUB_REF_NAME)
#
# Run from the repository's root, in the release workflow's checkout.
set -euo pipefail

record="${1:?usage: acceptance-record-matches-tag.sh <record>}"
tag="${GITHUB_REF_NAME:?GITHUB_REF_NAME is required}"

recorded=$(sed -n '2s/^commit \([0-9a-f]\{40\}\)$/\1/p' "$record")
if [ -z "$recorded" ]; then
	echo "::error::${record} names no commit: its second line is not 'commit <sha>'" >&2
	exit 1
fi

# The commit is on the release PR's head, not on main's history, and the
# branch is usually deleted once merged. GitHub serves a commit by its id
# whatever ref holds it, refs/pull/<n>/head included, which outlives the
# branch; actions/checkout fetches by id the same way. No PR number needed.
if ! git fetch --quiet --no-tags origin "$recorded"; then
	echo "::error::${record} names commit ${recorded}, which origin does not have" >&2
	echo "The run tested a commit that was never pushed, or was rewritten" >&2
	echo "before it was. Run the acceptance again at the release PR's head." >&2
	exit 1
fi

differ=$(git diff --name-status "$recorded" "refs/tags/${tag}" -- . \
	':!.github/macos-acceptance' ':!.github/windows-acceptance')
if [ -z "$differ" ]; then
	echo "${tag} is the tree ${record} ran at (${recorded})"
	exit 0
fi

echo "::error::${tag} is not the tree ${record} ran at (${recorded})" >&2
echo "These files differ between the commit it tested and the tag:" >&2
echo "$differ" >&2
echo >&2
echo "Run the acceptance again on the code being released, merge its record," >&2
echo "and tag that merge instead." >&2
exit 1
