#!/usr/bin/env bash
# Prepares a release archive with integrity hashes and generated files patched in.
# Called by release_ruleset.yaml as: release_prep.sh <tag>
# Writes release notes to stdout.
set -o errexit -o nounset -o pipefail

TAG=${1}

# ---- Changelog ------------------------------------------------------------
# GitHub's auto-generated notes are disabled in the release workflows
# (generate_release_notes: false) because they (a) diff against the previous
# tag of ANY prefix and (b) list every PR in the repo regardless of which
# artifact it touched. We generate the changelog ourselves instead so it
# contains exactly the changes to THIS artifact since the previous release on
# the SAME version line.
#
#   emit_changelog <tag-prefix> [pathspec...]
#
# <tag-prefix> selects the version line (e.g. "js-v", "prebuilt-v"); the
# previous release is the next-lower tag sharing that prefix. The optional
# pathspecs restrict the log to the artifact's subtree (omit to include the
# whole repo, e.g. the prebuilt binary which is built from all of it).
emit_changelog() {
	local prefix="$1"
	shift
	local paths=("$@")

	# Release runners often check out shallow / without tags; deepen so the
	# tag list and the prev..TAG range are complete. Best-effort, offline-safe.
	git fetch --tags --quiet 2>/dev/null || true
	git fetch --tags --unshallow --quiet 2>/dev/null || true

	# Previous release on the same version line: version-sort the tags sharing
	# this prefix, find TAG, and take the entry just below it.
	local prev
	prev=$(git tag --list "${prefix}*" --sort=-version:refname |
		grep -x -F -A1 -- "$TAG" | tail -n1)

	local range
	if [[ -z "$prev" || "$prev" == "$TAG" ]]; then
		range="$TAG" # First release on this line: full history up to the tag.
		prev=""
	else
		range="${prev}..${TAG}"
	fi

	local log
	log=$(git log --no-merges --format='- %s' "$range" -- "${paths[@]}")

	echo "## What's Changed"
	echo
	if [[ -n "$log" ]]; then
		echo "$log"
	else
		echo "_No changes to this artifact since ${prev:-the initial commit}._"
	fi
	echo

	if [[ -n "$prev" ]]; then
		# Derive owner/repo from the origin remote for the compare link.
		local remote owner_repo
		remote=$(git config --get remote.origin.url || true)
		owner_repo=$(sed -E 's#(git@github.com:|https://github.com/)##; s#\.git$##' <<<"$remote")
		if [[ -n "$owner_repo" ]]; then
			echo "**Full Changelog**: https://github.com/${owner_repo}/compare/${prev}...${TAG}"
			echo
		fi
	fi
}

# Prints the bazel_dep + archive_override that consume <module> from the
# release archive of <tag> on GitHub, verified with <integrity>.
#
#   archive_override_snippet <module> <tag> <integrity>
archive_override_snippet() {
	cat <<EOF
bazel_dep(name = "$1")
archive_override(
    module_name = "$1",
    integrity = "$3",
    strip_prefix = "aspect-gazelle-$2",
    urls = ["https://github.com/aspect-build/aspect-gazelle/releases/download/$2/aspect-gazelle-$2.tar.gz"],
)
EOF
}

# Prints the Subresource Integrity value (sha256-<base64>) of a file.
sri_sha256() {
	local digest
	digest=$(openssl dgst -sha256 -binary "$1" | openssl base64 -A) || return
	echo "sha256-${digest}"
}

# ---- Source-module releases (aspect_gazelle_js, _orion, _runner, ...) ----
# These ship no prebuilt binaries; the archive is just the module's subtree
# hoisted to the archive root. Add a module by adding a
# "<tag-prefix>*) <module root>" case below (and its .bcr templates if it is
# published to the BCR).
#
# The archive's MODULE.bazel keeps its checked-in version (unset); publish-to-bcr
# stamps the release version into the BCR entry as module_dot_bazel_version.patch.
#
# SRC_MODULE_ON_BCR says whether the module is published to the BCR, and must
# match the publish_to_bcr input its release workflow passes. The release notes
# show a versioned bazel_dep for a BCR module and an archive_override of the
# release archive for any other.
#
# SRC_MODULE_DEPS lists the in-repo dirs the module depends on, so the changelog
# also reports changes to those shared modules (e.g. common). Set it to the
# module's actual deps. treesitter is excluded: it has its own release line.
SRC_MODULE_ROOT=""
SRC_MODULE_DEPS=""
SRC_MODULE_ON_BCR=""
case "$TAG" in
js-v*)
	SRC_MODULE_ROOT="language/js"
	SRC_MODULE_DEPS="common"
	SRC_MODULE_ON_BCR="true"
	;;
orion-v*)
	SRC_MODULE_ROOT="language/orion"
	SRC_MODULE_DEPS="common"
	SRC_MODULE_ON_BCR="false"
	;;
treesitter-v*)
	SRC_MODULE_ROOT="treesitter"
	SRC_MODULE_ON_BCR="false"
	;;
	# kotlin-v*) SRC_MODULE_ROOT="language/kotlin"; SRC_MODULE_DEPS="common" ;;
	# runner-v*) SRC_MODULE_ROOT="runner";          SRC_MODULE_DEPS="common" ;;
esac
if [[ -n "$SRC_MODULE_ROOT" ]]; then
	# Tag carries the module's prefix (e.g. js-v1.2.3), so the archive is
	# aspect-gazelle-js-v1.2.3.tar.gz, matching strip_prefix "aspect-gazelle-{TAG}"
	# in the module's .bcr source.template.json.
	MODULE_VERSION="${TAG#*-v}"
	PREFIX="aspect-gazelle-${TAG}"
	ARCHIVE="aspect-gazelle-${TAG}.tar.gz"

	UNPACK_DIR=$(mktemp -d)
	mkdir -p "${UNPACK_DIR}/${PREFIX}"
	# git archive yields ${PREFIX}/${SRC_MODULE_ROOT}/...; strip the PREFIX + the
	# module-root segments so MODULE.bazel lands at the archive root. Strip count
	# = 1 (PREFIX) + module-root segments = (slashes in root) + 2.
	ROOT_SLASHES=$(tr -cd '/' <<<"$SRC_MODULE_ROOT" | wc -c)
	git archive --format=tar --prefix="${PREFIX}/" "${TAG}" -- "$SRC_MODULE_ROOT" |
		tar --strip-components=$((ROOT_SLASHES + 2)) -xf - -C "${UNPACK_DIR}/${PREFIX}"

	# Module name + dep pins, surfaced in the consumer setup notes below.
	MODULE_NAME=$(sed -n 's/^    name = "\([^"]*\)",$/\1/p' "${UNPACK_DIR}/${PREFIX}/MODULE.bazel" | head -1)
	LLVM_VERSION=$(sed -n 's/.*bazel_dep(name = "llvm", version = "\([^"]*\)").*/\1/p' \
		"${UNPACK_DIR}/${PREFIX}/MODULE.bazel")
	GRAMMARS_VERSION=$(sed -n 's/.*bazel_dep(name = "aspect_go_treesitter_grammars", version = "\([^"]*\)").*/\1/p' \
		"${UNPACK_DIR}/${PREFIX}/MODULE.bazel")
	USES_GO_TREE_SITTER=$(grep -c "github.com/tree-sitter/go-tree-sitter" "${UNPACK_DIR}/${PREFIX}/go.mod" || true)
	USES_PYTHON_GRAMMAR=0
	# Linked directly (a BUILD dep on the grammar) or through a dependency that
	# requires the grammar's Go module (the runner, via orion and rules_python).
	if grep -rq --include=BUILD.bazel "@aspect_go_treesitter_grammars//python" "${UNPACK_DIR}/${PREFIX}" ||
		grep -q "github.com/tree-sitter/tree-sitter-python" "${UNPACK_DIR}/${PREFIX}/go.mod"; then
		USES_PYTHON_GRAMMAR=1
	fi
	if [[ "$GRAMMARS_VERSION" == "0.0.0" ]]; then
		echo "${MODULE_NAME} depends on unreleased aspect_go_treesitter_grammars 0.0.0; bump it to a published treesitter-v* version" >&2
		exit 1
	fi

	# The in-repo .bazelrc imports %workspace%/../../tools/*.bazelrc, which don't
	# exist in the standalone archive. Nothing in the BCR flow runs bazel at the
	# module root (the bcr_test_module under e2e/smoke carries its own
	# self-contained .bazelrc), so drop it from the published archive.
	rm -f "${UNPACK_DIR}/${PREFIX}/.bazelrc"

	# These pins are for checkout development. A consumed module's .bazelversion
	# is ignored, and BCR presubmit controls the Bazel version for the test module.
	find "${UNPACK_DIR}/${PREFIX}" -name .bazelversion -delete

	# Drop the testonly golden-file fixtures; consumers don't need them and the
	# BCR flow doesn't use them (presubmit runs the e2e/smoke test module).
	rm -rf "${UNPACK_DIR}/${PREFIX}/tests"

	# BCR test modules may local_path_override sibling modules (e.g. the grammars)
	# that are outside this archive; drop those so BCR resolves them from the
	# registry. The override of the module under test points inside the archive.
	for f in "${UNPACK_DIR}/${PREFIX}"/e2e/*/MODULE.bazel; do
		[[ -f "$f" ]] || continue
		awk -v keep="$MODULE_NAME" '
			/^local_path_override\(/ { blk = $0; inblk = 1; drop = 0; next }
			inblk {
				blk = blk "\n" $0
				if ($0 ~ /module_name = "/ && index($0, "\"" keep "\"") == 0) drop = 1
				if ($0 ~ /^\)/) { if (!drop) print blk; inblk = 0 }
				next
			}
			{ print }
		' "$f" >"$f.tmp" && mv "$f.tmp" "$f"
	done

	tar -czf "$ARCHIVE" -C "$UNPACK_DIR" "${PREFIX}"
	rm -rf "$UNPACK_DIR"

	cat <<EOF
> [!NOTE]
> \`${MODULE_NAME}\` is only needed when **building the Gazelle binary from source**.
> If you use [\`aspect_gazelle_prebuilt\`](https://github.com/aspect-build/aspect-gazelle/tree/main/prebuilt), its functionality is already included in the prebuilt binary and no other \`aspect_gazelle_*\` module is required.
EOF
	if [[ "$SRC_MODULE_ON_BCR" == "true" ]]; then
		cat <<EOF

Add to your \`MODULE.bazel\`:

\`\`\`starlark
bazel_dep(name = "${MODULE_NAME}", version = "${MODULE_VERSION}")
\`\`\`
EOF
	else
		MODULE_INTEGRITY=$(sri_sha256 "$ARCHIVE")
		MODULE_DEP=$(archive_override_snippet "$MODULE_NAME" "$TAG" "$MODULE_INTEGRITY")
		cat <<EOF

\`${MODULE_NAME}\` is not published to the Bazel Central Registry. Add it to your
\`MODULE.bazel\` from this release's archive:

\`\`\`starlark
${MODULE_DEP}
\`\`\`

See [its README](https://github.com/aspect-build/aspect-gazelle/blob/${TAG}/${SRC_MODULE_ROOT}/README.md) for the rest of the setup.
EOF
	fi

	if [[ -n "$LLVM_VERSION" ]]; then
		cat <<EOF

The gazelle binary embeds a cgo Rust parser. \`${MODULE_NAME}\` (transitively)
registers the LLVM + Rust toolchains, but \`@llvm\` must be declared so it's
visible by apparent name for the \`.bazelrc\` flags below:

\`\`\`starlark
bazel_dep(name = "llvm", version = "${LLVM_VERSION}")
\`\`\`

The cgo parser links against a hermetic LLVM toolchain. These flags configure it
and **cannot** propagate from a dependency module (which is why this module ships
no root \`.bazelrc\`), so add them to your own \`.bazelrc\`:

\`\`\`
common --repo_env=BAZEL_DO_NOT_DETECT_CPP_TOOLCHAIN=1
common --repo_env=BAZEL_NO_APPLE_CPP_TOOLCHAIN=1
common --@llvm//config:experimental_stub_libgcc_s=True
common --linkopt=-no-pie
\`\`\`
EOF
	fi

	# Go module overrides the tree-sitter runtime and grammars need, as in
	# treesitter/README.md. Only the root module's overrides are honored.
	GO_DEPS_OVERRIDES=""
	if [[ "$USES_GO_TREE_SITTER" != "0" ]]; then
		GO_DEPS_OVERRIDES+='go_deps.gazelle_override(
    build_file_generation = "off",
    path = "github.com/tree-sitter/go-tree-sitter",
)
go_deps.module_override(
    patch_strip = 1,
    patches = ["@aspect_go_treesitter_grammars//patches:go-tree-sitter-build.patch"],
    path = "github.com/tree-sitter/go-tree-sitter",
)
'
	fi
	if [[ "$USES_PYTHON_GRAMMAR" != "0" ]]; then
		GO_DEPS_OVERRIDES+='go_deps.gazelle_override(
    build_file_generation = "off",
    path = "github.com/tree-sitter/tree-sitter-python",
)
go_deps.module_override(
    patch_strip = 1,
    patches = ["@aspect_go_treesitter_grammars//patches:tree-sitter-python-build.patch"],
    path = "github.com/tree-sitter/tree-sitter-python",
)
'
	fi

	if [[ -n "$GO_DEPS_OVERRIDES" ]]; then
		# aspect_go_treesitter_grammars is not on the BCR: pin the published
		# release archive of the version this module depends on.
		GRAMMARS_DEP=""
		if [[ -n "$GRAMMARS_VERSION" ]]; then
			GRAMMARS_TAG="treesitter-v${GRAMMARS_VERSION}"
			GRAMMARS_ARCHIVE=$(mktemp)
			curl --fail --silent --show-error --location --retry 3 --output "$GRAMMARS_ARCHIVE" \
				"https://github.com/aspect-build/aspect-gazelle/releases/download/${GRAMMARS_TAG}/aspect-gazelle-${GRAMMARS_TAG}.tar.gz"
			GRAMMARS_INTEGRITY=$(sri_sha256 "$GRAMMARS_ARCHIVE")
			GRAMMARS_DEP="$(archive_override_snippet aspect_go_treesitter_grammars "$GRAMMARS_TAG" "$GRAMMARS_INTEGRITY")

"
			rm -f "$GRAMMARS_ARCHIVE"
		fi
		cat <<EOF

The tree-sitter runtime and grammars need Go module overrides that add Bazel
build files Gazelle cannot generate. Go module overrides are only honored in
the root module, so add to your own \`MODULE.bazel\`:

\`\`\`starlark
${GRAMMARS_DEP}go_deps = use_extension("@gazelle//:extensions.bzl", "go_deps")
${GO_DEPS_OVERRIDES}\`\`\`
EOF
	fi

	# Changes under this module's subtree and its in-repo deps (e.g. common),
	# since the previous <prefix> tag.
	echo
	emit_changelog "${TAG%%-v*}-v" "$SRC_MODULE_ROOT" $SRC_MODULE_DEPS
	exit 0
fi

if [[ "$TAG" != prebuilt-* ]]; then
	echo "Unknown tag format: ${TAG}" >&2
	exit 1
fi

MODULE_VERSION="${TAG#prebuilt-v}"
PREFIX="aspect-gazelle-${TAG}"
ARCHIVE="aspect-gazelle-${TAG}.tar.gz"
PLATFORMS=(linux_amd64 linux_arm64 darwin_amd64 darwin_arm64)
ARCHIVE_TMP=$(mktemp)

UNPACK_DIR=$(mktemp -d)
mkdir -p "${UNPACK_DIR}/${PREFIX}"
git archive --format=tar --prefix="${PREFIX}/" "${TAG}" -- prebuilt |
	tar --strip-components=2 -xf - -C "${UNPACK_DIR}/${PREFIX}"
tar -cf "$ARCHIVE_TMP" -C "$UNPACK_DIR" "${PREFIX}"
rm -rf "$UNPACK_DIR"

# ---- Build prebuilt binaries ----
mkdir -p artifacts
for platform in "${PLATFORMS[@]}"; do
	(cd runner && bazel run \
		--run_under cp \
		--config=release \
		"//:gazelle_prebuilt_bin.${platform}" \
		"$PWD/../artifacts/aspect_gazelle-${platform}")
done

# Generate sha256 files per binary
for platform in "${PLATFORMS[@]}"; do
	sha256sum "artifacts/aspect_gazelle-${platform}" | awk '{print $1}' >"artifacts/aspect_gazelle-${platform}.sha256"
done

# ---- Patch files in the archive ----
PATCH_DIR=$(mktemp -d)
mkdir -p "${PATCH_DIR}/${PREFIX}"

# integrity.bzl with real hashes and tag
{
	echo '"Generated at release time by release_prep.sh."'
	echo
	echo 'PREBUILT_BINARY_INTEGRITY = {'
	for platform in "${PLATFORMS[@]}"; do
		sha=$(cat "artifacts/aspect_gazelle-${platform}.sha256")
		echo "    \"${platform}\": \"${sha}\","
	done
	echo '}'
	echo "PREBUILT_TAG = \"${TAG}\""
} >"${PATCH_DIR}/${PREFIX}/integrity.bzl"

# def.bzl generated from runner/def.bzl
{
	echo "# Generated from runner/def.bzl by the release process. Do not edit manually."
	sed 's/@aspect_gazelle_runner/@aspect_gazelle_prebuilt/g' runner/def.bzl
} >"${PATCH_DIR}/${PREFIX}/def.bzl"

# Delete placeholder files from the archive and append patched ones
tar --file "$ARCHIVE_TMP" --delete \
	"${PREFIX}/integrity.bzl" \
	"${PREFIX}/def.bzl"

tar --file "$ARCHIVE_TMP" --append \
	-C "$PATCH_DIR" \
	"${PREFIX}/integrity.bzl" \
	"${PREFIX}/def.bzl"

gzip <"$ARCHIVE_TMP" >"$ARCHIVE"

cat <<EOF
> [!NOTE]
> \`aspect_gazelle_prebuilt\` is the only module you need — every language and extension is already compiled into the prebuilt binary.
> The other \`aspect_gazelle_*\` modules (\`aspect_gazelle_js\`, \`aspect_gazelle_kotlin\`, \`aspect_gazelle_orion\`, \`aspect_gazelle_runner\`, ...) are only used when building the Gazelle binary from source.

Add to your \`MODULE.bazel\`:

\`\`\`starlark
bazel_dep(name = "aspect_gazelle_prebuilt", version = "${MODULE_VERSION}")
\`\`\`

Then in your \`BUILD.bazel\`:

\`\`\`starlark
load("@aspect_gazelle_prebuilt//:def.bzl", "aspect_gazelle")

aspect_gazelle(
    name = "gazelle",
    languages = ["js", "python"],
    extensions = ["//tools/gazelle:my_rule.star"],
)
\`\`\`
EOF

# Changes that affect the prebuilt binary, since the previous prebuilt-v tag.
# The binary is compiled from the runtime source dirs (runner + all language
# plugins + treesitter + common); the prebuilt module wiring and root build/dep
# files (MODULE.bazel, go.work*) also determine what ships. Pure-docs, CI and
# build-tooling changes are intentionally excluded as they don't alter the binary.
echo
emit_changelog "prebuilt-v" \
	prebuilt runner language treesitter common \
	MODULE.bazel BUILD.bazel go.work go.work.sum
