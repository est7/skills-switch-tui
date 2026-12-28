#!/usr/bin/env bash
# The promotion check of skill cut-release, version 3.
# The skill's file is the source. A repository carries a byte-identical copy at
# scripts/verify-promote.sh, and --rc refuses a commit whose copy differs.
#
# verify-promote.sh --rc vX.Y.Z-rc.N [COMMIT]        may COMMIT (default HEAD) be tagged and pushed as this candidate?
# verify-promote.sh --rc-local vX.Y.Z-rc.N [COMMIT]  the same for a repository whose Actions cannot run
# verify-promote.sh --fallback vX.Y.Z-rc.N           may this pushed candidate's full suite run on this machine?
# verify-promote.sh --no-machine vX.Y.Z-rc.N         which jobs of its full.yml run got no machine, and what may be done?
# verify-promote.sh vX.Y.Z                           may the local annotated tag be pushed?
# verify-promote.sh --local DIR vX.Y.Z               the same, to publish the files full-local.sh left in DIR
# verify-promote.sh --ci vX.Y.Z                      the same inside release.yml, where the tag is already on origin
#
# Exit 0 allows, 1 refuses with the reason on stderr, 2 is a usage error. On
# stdout, an allowed promotion prints rc=<tag> and, unless --local, run_id=<full.yml
# run> and run_attempt=<n>, in $GITHUB_OUTPUT form; --fallback prints the
# candidate's commit; --no-machine prints "rerun RUN ATTEMPT", or "here RUN COMMIT"
# and a line "LABEL<tab>JOB" for each job that may run on this machine instead.
# Needs git, gh, ruby, and shasum; runs on Bash 3.2.
set -euo pipefail

die() { echo "refused: $*" >&2; exit 1; }
usage() { sed -n '6,12s/^# //p' "$0" >&2; exit 2; }

mode=final max=1 files=
case "${1:-}" in
  --rc | --rc-local) mode=${1#--} max=2; shift ;;
  --fallback | --no-machine | --ci) mode=${1#--}; shift ;;
  --local) mode=local files=${2:-}; shift; [ $# -eq 0 ] || shift ;;
  -*) usage ;;
esac
if [ $# -lt 1 ] || [ $# -gt $max ]; then usage; fi
tag=$1

num='(0|[1-9][0-9]*)'
final_re="^v$num\\.$num\\.$num\$"
rc_re="^v$num\\.$num\\.$num-rc\\.[1-9][0-9]*\$"

# Sets published (the ref line of $final on origin, if any), top_n, and top_sha
# (the highest candidate by number, and the commit it points at).
read_origin() {
  local refs top
  refs=$(git ls-remote --tags origin "refs/tags/$final" "refs/tags/$final-rc.*") || die "cannot read the tags on origin"
  published=$(awk -v ref="refs/tags/$final" '$2 == ref' <<<"$refs")
  top=$(awk -v prefix="refs/tags/$final-rc." '
    index($2, prefix) == 1 {
      n = substr($2, length(prefix) + 1)
      peeled = sub(/\^\{\}$/, "", n)
      if (n ~ /^[1-9][0-9]*$/ && (peeled || !(n in sha))) sha[n] = $1
    }
    END { for (n in sha) print n, sha[n] }' <<<"$refs" | sort -n | tail -n 1)
  top_n=${top%% *}
  top_sha=${top##* }
}

# A tag runs the workflow files of the commit it points at, so read them there.
# Pushing the candidate must start full.yml alone, pushing the final tag
# release.yml alone; no job of release.yml may run when this check refuses, and
# full.yml must be unable to publish. Where Actions cannot run, the two may be
# missing, but nothing else may start either. "current" also wants a release.yml
# that can publish a run in which a job was replaced. Prints full.yml when the
# candidate's tag starts it.
check_workflows() { # current|required|optional COMMIT FINAL RC
  ruby - "$@" <<'RUBY'
require "yaml"
need, commit, final, rc = ARGV
at = "at #{commit[0, 12]}"

def refuse(why)
  abort "refused: #{why}"
end

# GitHub's filter pattern syntax, matched against the whole tag name.
def match?(pattern, tag)
  body = pattern.gsub(/\\.|\*\*|\[[^\]]*\]|./) do |t|
    case t
    when "**" then ".*"
    when "*" then "[^/]*"
    when "?", "+", /\A\[/ then t
    else Regexp.escape(t.delete_prefix("\\"))
    end
  end
  Regexp.new("\\A(?:#{body})\\z").match?(tag)
end

def starts_on?(events, tag)
  events = Array(events).to_h { |e| [e, nil] } unless events.is_a?(Hash)
  return true if events.key?("create")
  return false unless events.key?("push")
  push = events["push"] || {}
  if push.key?("tags")
    # The last pattern that matches decides; "!" excludes.
    Array(push["tags"]).map(&:to_s).reduce(false) do |on, p|
      match?(p.delete_prefix("!"), tag) ? !p.start_with?("!") : on
    end
  elsif push.key?("tags-ignore")
    Array(push["tags-ignore"]).none? { |p| match?(p.to_s, tag) }
  else
    !push.key?("branches") && !push.key?("branches-ignore")
  end
end

dir = ".github/workflows/"
paths = IO.popen(["git", "ls-tree", "--full-tree", "--name-only", commit, dir], &:read).lines.map(&:chomp)
flows = paths.grep(/\.ya?ml\z/).to_h do |path|
  begin
    text = IO.popen(["git", "show", "#{commit}:#{path}"], &:read)
    flow = YAML.safe_load(text, aliases: true)
    events = flow.key?(true) ? flow[true] : flow["on"]
    [path.delete_prefix(dir), [flow, starts_on?(events, rc), starts_on?(events, final)]]
  rescue StandardError, Psych::Exception => e
    refuse "cannot read #{path} #{at}: #{e.message}"
  end
end

{ rc => ["full.yml", 1], final => ["release.yml", 2] }.each do |tag, (want, column)|
  started = flows.select { |_, row| row[column] }.keys
  extra = started - [want]
  refuse "pushing #{tag} would also start #{extra.join(", ")} #{at}; its tag trigger is too wide" if extra.any?
  refuse "pushing #{tag} would not start #{want} #{at}" if started.empty? && need != "optional"
end

# What release.yml's verify job is made of. Only a job of exactly this shape
# counts as the check: any other key or step could let it pass without checking.
CHECK_KEYS = %w[name runs-on timeout-minutes permissions outputs steps]
CHECK_PERMISSIONS = %w[contents actions checks statuses].to_h { |scope| [scope, "read"] }
CHECK_OUTPUTS = %w[run_id run_attempt].to_h { |name| [name, "${{ steps.verify.outputs.#{name} }}"] }
CHECK_STEPS = YAML.safe_load(<<'STEPS')
- uses: actions/checkout
  with:
    fetch-depth: 0
- id: verify
  env:
    GH_TOKEN: ${{ github.token }}
    GH_REPO: ${{ github.repository }}
    TAG: ${{ github.ref_name }}
  run: scripts/verify-promote.sh --ci "$TAG" >> "$GITHUB_OUTPUT"
STEPS

def check?(job)
  first, *rest = job["steps"]
  return false unless first.is_a?(Hash) && (job.keys - CHECK_KEYS).empty?
  [first.merge("uses" => first["uses"].to_s[/\A[^@]+/]), *rest] == CHECK_STEPS
end

release = flows["release.yml"]
if release && release[2]
  jobs = release[0]["jobs"] || {}
  held = jobs.keys.select { |name| check?(jobs[name]) }
  refuse "release.yml #{at} publishes even when verify-promote.sh --ci refuses: it needs the template's verify job, unchanged" if held.empty?
  checks = jobs.values_at(*held)
  # GitHub skips a job when one it needs failed or was skipped, unless the job's
  # condition calls a status function.
  waiting = jobs.reject { |_, job| job["if"].to_s.match?(/\b(always|cancelled|failure|success)\s*\(/i) }
  loop do
    more = waiting.keys.select { |name| (Array(waiting[name]["needs"]) & held).any? } - held
    break if more.empty?
    held += more
  end
  # The check has to read why a job got no machine, and has to tell the next job
  # which attempt it read.
  if need == "current" && checks.any? { |job| job["permissions"] != CHECK_PERMISSIONS || job["outputs"] != CHECK_OUTPUTS }
    refuse "the verify job of release.yml #{at} has other permissions or outputs than the template's; take release.yml from the template again, publish included"
  end
  loose = jobs.keys - held
  refuse "job #{loose.join(", ")} of release.yml #{at} can run when verify-promote.sh --ci refuses" if loose.any?
end

exit unless flows.key?("full.yml")
puts "full.yml" if flows["full.yml"][1]
full = flows["full.yml"][0]
jobs = full["jobs"].values
grants = [full["permissions"], *jobs.map { |j| j["permissions"] }]
refuse "full.yml #{at} sets no top-level permissions" if grants[0].nil?
refuse "full.yml #{at} has a write permission" if grants.to_s.include?("write")
if full.to_s.match?(/\$\{\{[^}]*\bsecrets\b/) || jobs.any? { |j| j.key?("secrets") }
  refuse "full.yml #{at} uses a secret"
end
RUBY
}

# A repository declares device tests by having a `hil` target in its Makefile.
declares_hil() { # COMMIT
  local f text word='[A-Za-z0-9_.-]+'
  for f in GNUmakefile makefile Makefile; do
    text=$(git show "$1:$f" 2>/dev/null) || continue
    grep -Eq "^(${word}[[:space:]]+)*hil([[:space:]]+${word})*[[:space:]]*:([^=]|\$)" <<<"$text"
    return
  done
  return 1
}

# Prints "STATE DESCRIPTION URL" of the newest status with this context.
status_of() { # COMMIT CONTEXT
  gh api "repos/{owner}/{repo}/commits/$1/status?per_page=100" --jq "
    .statuses[] | select(.context == \"$2\") | \"\\(.state) \\(.description // \"\") \\(.target_url // \"\")\"" ||
    die "cannot read the statuses of $1"
}

# Refuses unless GitHub could not run the suite on this commit. A run that never
# started has the conclusion "failure", as a red one has; its jobs tell them
# apart: in every attempt, each one failed or was skipped with no step and no runner.
check_never_started() { # COMMIT RC STARTED(what the candidate's tag starts)
  local runs id result source jobs ran seen=
  git cat-file -e "$1:.github/workflows/full.yml" 2>/dev/null || return 0
  runs=$(gh api "repos/{owner}/{repo}/actions/workflows/full.yml/runs?head_sha=$1&per_page=100" --jq "
    .workflow_runs[] | select(.head_sha == \"$1\") | \"\\(.id) \\(.conclusion // .status) \\(.event):\\(.head_branch)\"" --paginate) ||
    die "cannot read the runs of full.yml"
  while read -r id result source; do
    [ -n "$id" ] || continue
    [ "$source" != "push:$2" ] || seen=yes
    case "$result:$source" in
      "success:push:$2") die "full.yml run $id for $2 is green; promote that one" ;;
      success:*) ;;
      failure:*)
        jobs=$(gh api "repos/{owner}/{repo}/actions/runs/$id/jobs?filter=all&per_page=100" --jq '
          .jobs[] | if .steps == [] and (.runner_id // 0) == 0 and (.conclusion == "failure" or .conclusion == "skipped")
          then "idle" else "\(.name) \(.conclusion // .status)" end' --paginate) || die "cannot read the jobs of run $id"
        [ -n "$jobs" ] || die "full.yml run $id has no jobs, so its workflow file is broken"
        ran=$(grep -vx idle <<<"$jobs" | tr '\n' ',') || true
        [ -z "$ran" ] || die "full.yml run $id did run on ${1:0:12} and is red: ${ran%,}" ;;
      *) die "full.yml run $id on ${1:0:12} is $result, which is not a run that could not start" ;;
    esac
  done <<<"$runs"
  [ -n "$seen" ] || [ -z "$3" ] || die "full.yml has no run for $2 yet"
}

# Sets run_id, run_attempt, and result of the newest run that the candidate's tag
# started. For such a run, GitHub stores the tag name in head_branch.
read_run() { # COMMIT RC
  local run
  run=$(gh api "repos/{owner}/{repo}/actions/workflows/full.yml/runs?event=push&head_sha=$1&per_page=100" --jq "
    [.workflow_runs[] | select(.event == \"push\" and .head_branch == \"$2\" and .head_sha == \"$1\")]
    | max_by(.run_number) | select(. != null) | \"\(.id) \(.run_attempt) \(.conclusion // .status)\"") || die "cannot read the runs of full.yml"
  [ -n "$run" ] || die "full.yml has no run for $2"
  read -r run_id run_attempt result <<<"$run"
}

# A job that no machine took ends as cancelled, without a step or a runner, as
# one does that somebody cancelled in the queue. Only GitHub's own annotation
# tells them apart.
no_machine='The job was not acquired by Runner of type hosted even after multiple attempts'
# Before a job may run elsewhere, GitHub was asked this often: once by the tag
# and three times by rerun-no-machine.sh.
starts_needed=4

# For a failed run: refuses unless every job of the newest attempt is green, or
# got no machine and never ran red on this commit. Sets lost (a line
# "LABEL<tab>JOB" for each that got none), starts (how often GitHub tried the
# one it tried least), and skipped (jobs that waited for them).
read_lost() { # COMMIT RC
  local red="full.yml run $run_id for $2 is failure" rows latest bad job label name_re='^[A-Za-z0-9 ._,/()-]+$'
  local attempt id begun verdict said tried other names
  rows=$(gh api "repos/{owner}/{repo}/actions/runs/$run_id/jobs?filter=all&per_page=100" --jq '
    .jobs[] | [.run_attempt, .id, (.started_at // "-"), (.labels | join(",") | if . == "" then "-" else . end),
      (if .conclusion == "cancelled" and .steps == [] and (.runner_id // 0) == 0 then "idle" else .conclusion // .status end),
      .name] | @tsv' --paginate) || die "$red, and its jobs cannot be read"
  latest=$(awk -F'\t' -v n="$run_attempt" '$1 == n' <<<"$rows")
  bad=$(awk -F'\t' '$5 !~ /^(success|skipped|idle)$/ { printf "%s%s is %s", sep, $6, $5; sep = ", " }' <<<"$latest")
  [ -z "$bad" ] || die "$red: $bad"
  skipped=$(awk -F'\t' '$5 == "skipped" { printf "%s%s", sep, $6; sep = ", " }' <<<"$latest")
  lost=$(awk -F'\t' '$5 == "idle" { print $4 "\t" $6 }' <<<"$latest")
  [ -n "$lost" ] || die "$red, and no job says why"
  [ -z "$(cut -f2 <<<"$lost" | sort | uniq -d)" ] || die "$red, and two of its jobs have the same name"
  names=$(cut -f2 <<<"$lost")

  starts=
  while IFS=$'\t' read -r label job; do
    [[ $job =~ $name_re ]] || die "$red, and the name of its job $job cannot be used"
    tried=
    while IFS=$'\t' read -r attempt id begun _ verdict _; do
      case "$verdict" in
        success | skipped) continue ;;
        idle) ;;
        *) die "$red: $job was $verdict in attempt $attempt" ;;
      esac
      said=$(gh api "repos/{owner}/{repo}/check-runs/$id/annotations?per_page=100" --jq '
        [.[] | select(.annotation_level == "failure") | .message] | unique | join("; ")') ||
        die "$red, and GitHub's reason for $job cannot be read"
      [ "$said" = "$no_machine" ] || die "$red: $job was cancelled in attempt $attempt (${said:-GitHub gives no reason})"
      tried+=$begun$'\n' # an attempt that did not start the job again repeats its entry
    done < <(awk -F'\t' -v job="$job" '$6 == job' <<<"$rows")
    tried=$(($(sort -u <<<"${tried%$'\n'}" | wc -l)))
    if [ -z "$starts" ] || [ "$tried" -lt "$starts" ]; then starts=$tried; fi
  done <<<"$lost"

  other=$(gh api "repos/{owner}/{repo}/actions/workflows/full.yml/runs?head_sha=$1&per_page=100" --jq "
    .workflow_runs[] | select(.head_sha == \"$1\" and .id != $run_id) | .id" --paginate) || die "cannot read the runs of full.yml"
  for id in $other; do
    rows=$(gh api "repos/{owner}/{repo}/actions/runs/$id/jobs?filter=all&per_page=100" --jq '
      .jobs[] | select(.conclusion != "success" and .conclusion != "skipped")
      | select(.conclusion == null or .steps != [] or (.runner_id // 0) != 0)
      | [.name, .conclusion // .status] | @tsv' --paginate) || die "cannot read the jobs of run $id"
    while IFS=$'\t' read -r job verdict; do
      ! grep -Fxq -- "$job" <<<"$names" || die "$red, and $job is $verdict in run $id of the same commit"
    done <<<"$rows"
  done
}

# Refuses unless this machine may stand in for every job in $lost.
check_replaceable() {
  local label job
  [ "$starts" -ge "$starts_needed" ] ||
    die "$(cut -f2 <<<"$lost" | paste -sd, -) got no machine in $starts of $starts_needed starts; rerun-no-machine.sh starts it again"
  [ -z "$skipped" ] || die "$skipped never ran, because a job it needs got no machine"
  while IFS=$'\t' read -r label job; do
    [[ $label =~ ^macos-(latest|[0-9]+)$ ]] || die "$job got no machine, and only GitHub can run a job for $label"
  done <<<"$lost"
}

# Refuses unless each job in $lost passed on this machine for this run, and the
# release notes say so.
check_replaced() { # COMMIT RC NOTES
  local job status line
  while IFS=$'\t' read -r _ job; do
    status=$(status_of "$1" "full-local: $job")
    [[ $status == "success $2 run $run_id: "* ]] ||
      die "$job got no machine and needs a successful status \"full-local: $job\" for $2 run $run_id; has: ${status:-none}"
    line="GitHub had no machine for $job. Run elsewhere: ${status#success }"
    line=${line%"${line##*[![:space:]]}"}
    grep -Fxq -- "$line" <<<"$3" || die "the release notes must have this line: $line"
    echo "replaced: $line" >&2
  done <<<"$lost"
}

if [ "$mode" = rc ] || [ "$mode" = rc-local ]; then
  [[ $tag =~ $rc_re ]] || die "$tag is not a candidate tag (vX.Y.Z-rc.N)"
  commit=$(git rev-parse --verify --quiet "${2:-HEAD}^{commit}") || die "no commit ${2:-HEAD}"
  final=${tag%-rc.*}
  read_origin
  [ -z "$published" ] || die "$final is already on origin; a fix goes out as the next patch version"
  [ -z "$top_n" ] || [ "${tag##*-rc.}" -gt "$top_n" ] || die "origin already has $final-rc.$top_n; use a higher number"
  if [ "$mode" = rc-local ]; then
    check_workflows optional "$commit" "$final" "$tag" >/dev/null
  else
    check_workflows current "$commit" "$final" "$tag" >/dev/null
    git show "$commit:scripts/verify-promote.sh" 2>/dev/null | cmp -s - "$0" ||
      die "scripts/verify-promote.sh at ${commit:0:12} is missing or differs from $0"
  fi
  echo "ok: $commit may be tagged $tag" >&2
  exit 0
fi

if [ "$mode" = fallback ]; then
  [[ $tag =~ $rc_re ]] || die "$tag is not a candidate tag (vX.Y.Z-rc.N)"
  final=${tag%-rc.*}
  read_origin
  [ -z "$published" ] || die "$final is already on origin"
  [ "$final-rc.$top_n" = "$tag" ] || die "$tag is not the highest candidate on origin (${top_n:+$final-rc.}${top_n:-none})"
  git fetch --quiet origin "refs/tags/$tag:refs/tags/$tag" || die "the local tag $tag is not the one on origin"
  started=$(check_workflows optional "$top_sha" "$final" "$tag")
  check_never_started "$top_sha" "$tag" "$started"
  echo "ok: the full suite of $tag may run on this machine" >&2
  echo "$top_sha"
  exit 0
fi

if [ "$mode" = no-machine ]; then
  [[ $tag =~ $rc_re ]] || die "$tag is not a candidate tag (vX.Y.Z-rc.N)"
  final=${tag%-rc.*}
  read_origin
  [ -z "$published" ] || die "$final is already on origin"
  [ "$final-rc.$top_n" = "$tag" ] || die "$tag is not the highest candidate on origin (${top_n:+$final-rc.}${top_n:-none})"
  git fetch --quiet origin "refs/tags/$tag:refs/tags/$tag" || die "the local tag $tag is not the one on origin"
  read_run "$top_sha" "$tag"
  [ "$result" != success ] || die "full.yml run $run_id for $tag is green; promote that one"
  [ "$result" = failure ] || die "full.yml run $run_id for $tag is $result"
  read_lost "$top_sha" "$tag"
  if [ "$starts" -lt "$starts_needed" ]; then
    echo "ok: run $run_id may start its jobs without a machine again ($starts of $starts_needed starts): $(cut -f2 <<<"$lost" | paste -sd, -)" >&2
    echo "rerun $run_id $run_attempt"
  else
    check_replaceable
    check_workflows current "$top_sha" "$final" "$tag" >/dev/null
    echo "ok: this machine may run instead: $(cut -f2 <<<"$lost" | paste -sd, -)" >&2
    printf '%s\n' "here $run_id $top_sha" "$lost"
  fi
  exit 0
fi

[[ $tag =~ $final_re ]] || die "$tag is not a release tag (vX.Y.Z)"
final=$tag
if [ "$mode" = ci ]; then
  # actions/checkout can leave an annotated tag lightweight.
  git fetch --quiet --force origin "refs/tags/$tag:refs/tags/$tag" || die "cannot fetch $tag"
fi
[ "$(git cat-file -t "refs/tags/$tag" 2>/dev/null)" = tag ] || die "there is no annotated tag $tag here"
notes=$(git tag -l "$tag" --format='%(contents:body)')
[[ $notes =~ [^[:space:]] ]] || die "the message of $tag has no body to use as release notes"
commit=$(git rev-parse "refs/tags/$tag^{commit}")

read_origin
[ "$mode" = ci ] || [ -z "$published" ] || die "$tag is already on origin, and a published tag never moves"
[ -n "$top_n" ] || die "origin has no $final-rc.N"
rc=$final-rc.$top_n
[ "$top_sha" = "$commit" ] || die "$rc, the highest candidate, is on ${top_sha:0:12}, but $tag is on ${commit:0:12}"

if [ "$mode" = local ]; then
  started=$(check_workflows optional "$commit" "$final" "$rc")
  check_never_started "$commit" "$rc" "$started"
  [ -f "$files/SHA256SUMS" ] || die "${files:-DIR} has no SHA256SUMS"
  status=$(status_of "$commit" full-local)
  [ "${status%% *}" = success ] || die "$commit needs a successful full-local status and has: ${status:-none}"
  digest=$(shasum -a 256 <"$files/SHA256SUMS")
  [[ $status == "success $rc sha256:${digest%% *} "* ]] || die "the files in $files are not the ones full-local.sh built for $rc"
  (cd "$files" && shasum -a 256 -c SHA256SUMS >/dev/null 2>&1) || die "a file in $files does not match SHA256SUMS"
  listed=$(sed 's/^[0-9a-f]* [ *]//' "$files/SHA256SUMS" | sort)
  [ "$listed" = "$(cd "$files" && find . -mindepth 1 ! -name SHA256SUMS | sed 's,^\./,,' | sort)" ] || die "$files holds something SHA256SUMS does not list"
else
  check_workflows required "$commit" "$final" "$rc" >/dev/null
  read_run "$commit" "$rc"
  if [ "$result" = failure ]; then
    read_lost "$commit" "$rc"
    check_replaceable
    check_workflows current "$commit" "$final" "$rc" >/dev/null
    check_replaced "$commit" "$rc" "$notes"
  elif [ "$result" != success ]; then
    die "full.yml run $run_id for $rc is $result"
  fi

  live=$(gh api "repos/{owner}/{repo}/actions/runs/$run_id/artifacts?name=candidate&per_page=100" \
    --jq '[.artifacts[] | select(.name == "candidate" and .expired == false)] | length') || die "cannot read the artifacts of run $run_id"
  [ "$live" -gt 0 ] || die "run $run_id has no candidate artifact left; tag the same commit as the next rc"
fi

if declares_hil "$commit"; then
  hil=$(status_of "$commit" hil)
  [ "${hil%% *}" = success ] || die "$commit needs a successful hil status and has: ${hil:-none}"
  echo "hil: $hil" >&2
fi

echo "ok: $tag may publish the files of $rc (${run_id:+run $run_id}${files:+built here, in $files})" >&2
echo "rc=$rc"
[ "$mode" = local ] || printf '%s\n' "run_id=$run_id" "run_attempt=$run_attempt"
