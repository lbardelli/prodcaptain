#!/bin/sh
# Verifies a native onboarding approval. Run from the consumer repository, after
# fetching the base (and the PR head) and checking the PR metadata:
#   sh <path to this file> <approval-record> <profile> <base-sha>
# Read-only. It checks the record against the profile, the approved documents at
# the reviewed, merge and base commits, each mapped section, and the profile's
# local checkout. Exit 0: verified. 1: failed, each failure on stderr as
# `approval:` (the evidence) or `checkout:` (fix the local checkout). 2: usage.
set -u
[ $# -eq 3 ] || { echo 'usage: verify-approval.sh <approval-record> <profile> <base-sha>' >&2; exit 2; }
record=$1 profile=$2 base=$3
factory=$(cd "$(dirname "$0")/../../.." && pwd -P) || exit 2
GIT_NO_REPLACE_OBJECTS=1
export GIT_NO_REPLACE_OBJECTS

t=$(mktemp -d "${TMPDIR:-/tmp}/verify-approval.XXXXXX") || exit 2
trap 'rm -rf "$t"' EXIT
trap 'exit 1' HUP INT TERM
rc=0
bad() { printf 'approval: %s\n' "$*" >&2; rc=1; }
local_bad() { printf 'checkout: %s\n' "$*" >&2; rc=1; }
die() { bad "$@"; exit 1; }
sha256() { shasum -a 256 <"$1" | awk '{print $1}'; }

jq -e -f "$factory/schemas/validate/onboarding-approval.jq" "$record" >/dev/null 2>&1 ||
  die "invalid approval record $record (schemas/validate/onboarding-approval.jq)"
jq -e -f "$factory/schemas/validate/profile.jq" "$profile" >/dev/null 2>&1 ||
  die "invalid profile $profile (schemas/validate/profile.jq)"
r() { jq -r "$1" "$record"; }
p() { jq -r "$1" "$profile"; }

[ "$(r .repo)" = "$(p '.github.repo // ""')" ] || die "the record's repo differs from the profile's github.repo"
[ "$(r .base_branch)" = "$(p '.github.base_branch // ""')" ] ||
  die "the record's base_branch differs from the profile's github.base_branch"

jq -e --slurpfile profile "$profile" '
  ([.docs[] | [.role, .path, .section]] | sort)
  == ([$profile[0].context.docs[] | [.role, .path, .section]] | sort)' "$record" >/dev/null ||
  die "docs[] does not cover exactly the profile's mapped roles, paths and sections"

assessed=$(r .assessed_base_sha) reviewed=$(r .reviewed_sha)
pr=$(r '.pr_url // ""') merge=$(r '.merge_sha // ""')
[ -z "$pr" ] || [ -n "$merge" ] || die "a PR-backed record has no merge_sha: add it after the merge"

printf '%s' "$base" | jq -R -s -e 'test("\\A([0-9a-f]{40}|[0-9a-f]{64})\\z")' >/dev/null ||
  die "base must be a full commit ID, got $base"
for c in "$assessed" "$reviewed" $merge "$base"; do
  [ "$(git cat-file -t "$c" 2>/dev/null)" = commit ] || die "missing commit $c: fetch it"
done
git merge-base --is-ancestor "$assessed" "$base" 2>/dev/null ||
  die "assessed base $assessed is not an ancestor of base $base (rolled back or rewritten): re-run the assessment"
[ -z "$merge" ] || git merge-base --is-ancestor "$merge" "$base" 2>/dev/null ||
  die "merge $merge is not reachable from base $base"

worktree=$(p .worktree)
git -C "$worktree" rev-parse --git-dir >/dev/null 2>&1 || die "the profile's worktree is not a git checkout: $worktree"

# anchor_count <file> <anchor>: how many places the section names. Explicit
# `{#anchor}` markers win; otherwise ATX headings, outside code fences, by
# their GitHub-style slug.
anchor_count() {
  ANCHOR=$2 perl -CSD -e '
    use utf8; use Encode qw(decode);
    my $a = decode("UTF-8", $ENV{ANCHOR});
    open my $h, "<", $ARGV[0] or die "$!\n";
    my @lines = <$h>;
    my $explicit = () = join("", @lines) =~ /\{#\Q$a\E\}/g;
    if ($explicit) { print "$explicit\n"; exit }
    my ($fence, $n) = ("", 0);
    for (@lines) {
      s/\r?\n\z//;
      if ($fence) { $fence = "" if /^ {0,3}(`{3,}|~{3,})\s*$/ && index($1, $fence) == 0; next }
      if (/^ {0,3}(`{3,}|~{3,})/) { $fence = $1; next }
      next unless /^ {0,3}#{1,6}[ \t]+(.*?)[ \t]*$/;
      my $s = $1;
      $s =~ s/(^|[ \t]+)#+$//;
      $s =~ s/!?\[([^\]]*)\]\([^)]*\)/$1/g;
      $s = lc $s;
      $s =~ s/[^\p{L}\p{M}\p{N}\p{Pc} -]//g;
      $s =~ s/ /-/g;
      $n++ if $s eq $a;
    }
    print "$n\n";
  ' "$1"
}

# entries_match <ls-tree -r -z output> <worktree> <dir>: each entry is on disk
# with its approved type and bytes. A symlink is compared by its stored target,
# never followed. Perl reads the names NUL-separated, so none arrives quoted.
entries_match() {
  perl -e '
    my ($list, $wt, $dir) = @ARGV;
    sub out { open my $h, "-|", "git", "-C", $wt, @_ or die "git: $!\n"; local $/; my $o = <$h>; close $h; $? ? undef : $o }
    open my $h, "<", $list or die "$list: $!\n";
    my @entries = do { local $/ = "\0"; map { chomp; $_ } <$h> };
    my $bad = 0;
    for (@entries) {
      my ($mode, $oid, $file) = /\A(\d+) \w+ ([0-9a-f]+)\t(.*)\z/s or die "unreadable tree entry\n";
      my $p = "$wt/$dir/$file";
      my $ok = 0;
      if ($mode eq "100644" || $mode eq "100755") {
        $ok = !-l $p && -f _ && (out("hash-object", "--no-filters", "--", "$dir/$file") // "") eq "$oid\n";
      } elsif ($mode eq "120000") {
        my $target = readlink $p;
        $ok = defined $target && $target eq (out("cat-file", "blob", $oid) // "");
      }
      next if $ok;
      print STDERR "checkout: $dir/$file: missing from $wt, or its type or bytes differ from the approved entry\n";
      $bad = 1;
    }
    exit $bad;
  ' "$@"
}

# A reused baseline, or a merge that is the base, names one commit twice: check
# each once. Every value is a full commit ID.
revisions=$(printf '%s\n' "$reviewed" $merge "$base" | awk '!seen[$0]++') ||
  die 'cannot list the revisions to check'
n=$(jq '.docs | length' "$record")
i=0
while [ "$i" -lt "$n" ]; do
  role=$(r ".docs[$i].role") path=$(r ".docs[$i].path")
  section=$(r ".docs[$i].section // \"\"") want=$(r ".docs[$i].sha256 // \"\"")
  i=$((i + 1))
  object=${path#./}
  object=${object%/}
  kind=blob
  [ "$role" != adr_dir ] || kind=tree
  first=
  for rev in $revisions; do
    got=$(git cat-file -t "$rev:$object" 2>/dev/null) || got=missing
    if [ "$got" != "$kind" ]; then
      bad "$role $path at $rev: expected a $kind, found $got"
      continue
    fi
    if [ "$kind" = tree ]; then
      tree=$(git rev-parse --verify "$rev:$object") || { bad "$role $path at $rev: cannot read the tree"; continue; }
      [ -n "$first" ] || first=$tree
      [ "$tree" = "$first" ] || bad "$role $path at $rev: the directory differs from the reviewed revision"
      continue
    fi
    git cat-file blob "$rev:$object" >"$t/blob" || { bad "$role $path at $rev: cannot read the file"; continue; }
    [ "$(sha256 "$t/blob")" = "$want" ] || bad "$role $path at $rev: hash differs from the approved hash"
    [ -n "$section" ] || continue
    count=$(anchor_count "$t/blob" "$section") || count=unreadable
    case $count in
      1) ;;
      0) bad "$role $path#$section at $rev: no such section, or an unsupported anchor: correct the mapping" ;;
      *) bad "$role $path#$section at $rev: ambiguous section ($count matches): correct the mapping" ;;
    esac
  done

  # The profiled local checkout.
  if [ "$kind" = tree ]; then
    verified=$(git rev-parse --verify --quiet "$base:$object") || continue
    head=$(git -C "$worktree" rev-parse --verify --quiet "HEAD:$object") || head=
    [ "$head" = "$verified" ] || local_bad "$path: HEAD of $worktree holds a different directory than base $base"
    # git status hides skip-worktree and assume-unchanged files: check each on disk.
    git ls-tree -r -z --full-tree "$verified" >"$t/tree" ||
      { local_bad "$path: cannot list the directory at base $base"; continue; }
    entries_match "$t/tree" "$worktree" "$object" ||
      local_bad "$path: the files in $worktree don't match base $base"
  elif [ ! -f "$worktree/$object" ]; then
    local_bad "$path: not a file in $worktree"
  elif [ "$(sha256 "$worktree/$object")" != "$want" ]; then
    local_bad "$path: the bytes in $worktree differ from the approved hash (local edit, older checkout, EOL conversion or a clean filter): fix the checkout"
  fi
  if status=$(git -C "$worktree" status --porcelain --untracked-files=all -- "$object"); then
    [ -z "$status" ] || local_bad "$path: uncommitted changes in $worktree"
  else
    local_bad "$path: git status failed in $worktree"
  fi
done

[ "$rc" -eq 0 ] || exit 1
if [ "$base" != "$assessed" ]; then
  printf 'base moved since the assessment; re-run it or record accepted drift:\n'
  git log --oneline "$assessed..$base" || exit 1
fi
printf 'verified: %s documents at base %s\n' "$n" "$base"
