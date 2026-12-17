#!/usr/bin/env bash
# GitHub project board helper. Board, repo and field names come from .claude/workflow.conf,
# and field/option IDs are looked up by name, so nothing here is tied to one repo.
# <card> is an issue number, or a PVTI_ item id (for draft cards).
# Usage:
#   board.sh list [--all]                   cards not Done (--all: every card), top to bottom:
#                                           status | #number | priority | size | title | type | item id
#   board.sh show <card>                    status | priority | size of one card
#   board.sh body <card>                    title and body of a card (works for drafts)
#   board.sh status <card> <backlog|ready|in-progress|in-review|done>
#   board.sh set <card> <priority|size|Field name> <option name>
#   board.sh add <issue-url>                add an issue to the board (lands in the default column)
#   board.sh convert <item-id>              turn a draft card into an issue; prints its number
#   board.sh order <card>...                put these cards at the top, in this order
#   board.sh blockers <issue>               issues that block it: #number state title
#   board.sh blocking <issue>               issues it blocks
#   board.sh block <blocked> <blocker>      record that <blocker> blocks <blocked>
#   board.sh fields                         the board's single-select fields and options
#   board.sh check                          verify the config matches the board
#   board.sh next                           the top Ready issue with no open blocker and no claim
#   board.sh claim <issue> [token]          claim a Ready issue: claim comment, In progress, assign
#                                           @me, then re-read; prints the token if this claim won,
#                                           exits 4 if another agent claimed it first
#   board.sh claims <issue>                 claim comments, oldest first: <comment id> <token>
#   board.sh release <issue> <token> [status]  drop that claim, unassign, set status (default ready)
#   board.sh promote <issue>                after <issue> is done: move each issue it blocked to
#                                           Ready if all its blockers are closed and it is groomed
#   board.sh pr <issue>                     open PR that closes <issue>: number branch state
#   board.sh budget                         GitHub API calls left; exits 3 and prints the seconds
#                                           to wait when below GITHUB_MIN_REMAINING
set -euo pipefail

cfg="$(dirname "$0")/workflow-config.sh"
conf() { bash "$cfg" get "$1" 2>/dev/null || { echo "error: $1 is not set; run: bash $cfg show" >&2; exit 2; }; }

repo="$(conf REPO)" owner="$(conf PROJECT_OWNER)" num="$(conf PROJECT_NUMBER)"
lc() { printf '%s' "$1" | tr '[:upper:]' '[:lower:]'; }
jq_str() { printf '"%s"' "$(printf '%s' "$1" | sed 's/[\\"]/\\&/g')"; } # a jq string literal

meta=""
meta_load() { # once per run, outside $(...): project id, item count, single-select field and option ids
  [ -z "$meta" ] || return 0
  meta="$(gh api graphql -f o="$owner" -F n="$num" -f query='fragment P on ProjectV2 { id items { totalCount }
      fields(first: 100) { nodes { ... on ProjectV2SingleSelectField { id name options { id name } } } } }
    query($o: String!, $n: Int!) { repositoryOwner(login: $o) {
      ... on User { projectV2(number: $n) { ...P } } ... on Organization { projectV2(number: $n) { ...P } } } }' \
    --jq '.data.repositoryOwner.projectV2 // empty | "\(.id) \(.items.totalCount)",
      (.fields.nodes[] | select(.options) | .id as $f | .name as $fn | .options[] | "\($fn)\t\(.name)\t\($f) \(.id)")')"
  [ -n "$meta" ] || { echo "error: project $owner/$num not found" >&2; exit 1; }
}
project_id() { meta_load; local l="${meta%%$'\n'*}"; echo "${l%% *}"; }

items_json() { # <jq>: the whole board, read once with --limit = its item count
  meta_load; local l="${meta%%$'\n'*}" n; n="${l#* }"; [ "$n" -gt 0 ] || n=1
  gh project item-list "$num" --owner "$owner" --limit "$n" --format json --jq "$1"
}

card_jq() { # <card> <jq over {id, number, title, type, status, priority, size}>; prints nothing if not on the board
  local v='... on ProjectV2ItemFieldSingleSelectValue { name }'
  local vals="s: fieldValueByName(name: \$s) { $v } p: fieldValueByName(name: \$p) { $v } z: fieldValueByName(name: \$z) { $v }"
  local norm='{id, number: (.content.number // null), title: (.content.title // ""), type: (.content.__typename // ""), status: .s.name, priority: .p.name, size: .z.name}'
  local args=(-f s="$(conf STATUS_FIELD)" -f p="$(conf PRIORITY_FIELD)" -f z="$(conf SIZE_FIELD)")
  case "$1" in
    PVTI_*) gh api graphql "${args[@]}" -f i="$1" -f query="query(\$i: ID!, \$s: String!, \$p: String!, \$z: String!) {
        node(id: \$i) { ... on ProjectV2Item { id $vals content { __typename
          ... on DraftIssue { title } ... on Issue { number title } ... on PullRequest { number title } } } } }" \
        --jq ".data.node // empty | select(.id) | $norm | $2" ;;
    *) local items="projectItems(first: 50, includeArchived: false) { nodes { id project { number owner {
          ... on User { login } ... on Organization { login } } } $vals } }"
       gh api graphql "${args[@]}" -f o="${repo%%/*}" -f r="${repo#*/}" -F n="$1" -f query="query(\$o: String!, \$r: String!, \$n: Int!, \$s: String!, \$p: String!, \$z: String!) {
        repository(owner: \$o, name: \$r) { issueOrPullRequest(number: \$n) { __typename
          ... on Issue { number title $items } ... on PullRequest { number title $items } } } }" \
        --jq ".data.repository.issueOrPullRequest as \$c | [(\$c.projectItems.nodes // [])[]
          | select(.project.number == $num and (.project.owner.login | ascii_downcase) == $(jq_str "$(lc "$owner")"))]
          | first // empty | . + {content: \$c} | $norm | $2" ;;
  esac
}

item_id() { # <card> -> PVTI_ id
  case "$1" in
    PVTI_*) echo "$1" ;;
    *) local id; id="$(card_jq "$1" .id)"
       [ -n "$id" ] || { echo "error: issue #$1 is not on the board" >&2; exit 1; }
       echo "$id" ;;
  esac
}

field_name() { # alias -> board field name
  case "$(lc "$1")" in
    status) conf STATUS_FIELD ;; priority) conf PRIORITY_FIELD ;; size) conf SIZE_FIELD ;; *) echo "$1" ;;
  esac
}

field_ids() { # <field name> <option name> -> "<field id> <option id>"
  meta_load; local out
  out="$(printf '%s\n' "$meta" | awk -F'\t' -v f="$1" -v o="$2" 'NR > 1 && $1 == f && $2 == o { print $3; exit }')"
  [ -n "$out" ] || { echo "error: no option '$2' in field '$1'. See: board.sh fields" >&2; exit 1; }
  echo "$out"
}

set_field() { # <card> <field name> <option name>
  meta_load; local item ids
  item="$(item_id "$1")"; ids="$(field_ids "$2" "$3")"
  gh project item-edit --project-id "$(project_id)" --id "$item" \
    --field-id "${ids%% *}" --single-select-option-id "${ids#* }" >/dev/null
  echo "#$1 $2 -> $3"
}

row_jq() { # jq that prints one card per line
  local s p z
  s="$(lc "$(conf STATUS_FIELD)")" p="$(lc "$(conf PRIORITY_FIELD)")" z="$(lc "$(conf SIZE_FIELD)")"
  printf '"\\(.[%s] // "-") | #\\(.content.number // "draft") | \\(.[%s] // "-") | \\(.[%s] // "-") | \\(.title) | \\(.content.type) | \\(.id)"' \
    "$(jq_str "$s")" "$(jq_str "$p")" "$(jq_str "$z")"
}

open_blockers() { # <issue> -> how many of its blockers are open
  gh api "repos/$repo/issues/$1/dependencies/blocked_by" --jq '[.[] | select(.state=="open")] | length'
}

claims() { # <issue> -> "<comment id> <token>" per claim comment, oldest first
  gh api "repos/$repo/issues/$1/comments" --paginate \
    --jq '.[] | select(.body | test("<!-- claim:[A-Za-z0-9_.-]+ -->")) | "\(.id) \(.body | capture("<!-- claim:(?<t>[A-Za-z0-9_.-]+) -->").t)"'
}

card_status() { # <issue> -> its Status option name
  card_jq "$1" '.status // ""'
}

case "${1:-}" in
  list)
    filter="select(.[$(jq_str "$(lc "$(conf STATUS_FIELD)")")] != $(jq_str "$(conf STATUS_DONE)"))"
    [ "${2:-}" = --all ] && filter="."
    meta_load; items_json ".items[] | $filter | $(row_jq)" ;;
  show)
    row="$(card_jq "$2" '"\(.status // "-") | #\(.number // "draft") | \(.priority // "-") | \(.size // "-") | \(.title) | \(.type) | \(.id)"')"
    case "$2" in PVTI_*) ;; *) [ -n "$row" ] || { echo "error: issue #$2 is not on the board" >&2; exit 1; } ;; esac
    [ -z "$row" ] || printf '%s\n' "$row" ;;
  body)
    case "$2" in
      PVTI_*) gh api graphql -f i="$2" -f query='query($i: ID!) { node(id: $i) { ... on ProjectV2Item { content { ... on DraftIssue { title body } } } } }' \
                --jq '.data.node.content // empty | "# \(.title)\n\n\(.body)"' ;;
      *) gh issue view "$2" --repo "$repo" --json title,body,labels,comments ;;
    esac ;;
  status)
    case "$(lc "${3:-}")" in
      backlog) o="$(conf STATUS_BACKLOG)" ;; ready) o="$(conf STATUS_READY)" ;;
      in-progress) o="$(conf STATUS_IN_PROGRESS)" ;; in-review) o="$(conf STATUS_IN_REVIEW)" ;;
      done) o="$(conf STATUS_DONE)" ;;
      *) echo "usage: status <card> <backlog|ready|in-progress|in-review|done>" >&2; exit 2 ;;
    esac
    set_field "$2" "$(conf STATUS_FIELD)" "$o" ;;
  set) [ $# -ge 4 ] || { echo "usage: set <card> <field> <option>" >&2; exit 2; }
    set_field "$2" "$(field_name "$3")" "$4" ;;
  add) gh project item-add "$num" --owner "$owner" --url "$2" --format json --jq .id ;;
  convert)
    rid="$(gh api "repos/$repo" --jq .node_id)"
    gh api graphql -f query='mutation($i:ID!,$r:ID!){convertProjectV2DraftIssueItemToIssue(input:{itemId:$i,repositoryId:$r}){item{content{... on Issue{number}}}}}' \
      -f i="$2" -f r="$rid" --jq .data.convertProjectV2DraftIssueItemToIssue.item.content.number ;;
  order)
    shift; pid="$(project_id)" prev=""
    q='mutation($p:ID!,$i:ID!,$a:ID){updateProjectV2ItemPosition(input:{projectId:$p,itemId:$i,afterId:$a}){clientMutationId}}'
    for c in "$@"; do
      i="$(item_id "$c")"
      if [ -z "$prev" ]; then gh api graphql -f query="$q" -f p="$pid" -f i="$i" >/dev/null
      else gh api graphql -f query="$q" -f p="$pid" -f i="$i" -f a="$prev" >/dev/null; fi
      prev="$i"; echo "placed $c"
    done ;;
  blockers|blocking)
    rel=blocked_by; [ "$1" = blocking ] && rel=blocking
    gh api "repos/$repo/issues/$2/dependencies/$rel" --jq '.[] | "#\(.number) \(.state) \(.title)"' ;;
  block)
    bid="$(gh api "repos/$repo/issues/$3" --jq .id)"
    gh api -X POST "repos/$repo/issues/$2/dependencies/blocked_by" -F issue_id="$bid" >/dev/null
    echo "#$3 now blocks #$2" ;;
  fields)
    gh project field-list "$num" --owner "$owner" --format json \
      --jq '.fields[] | select(.options) | "\(.name): \([.options[].name] | join(", "))"' ;;
  check)
    f="$(gh project field-list "$num" --owner "$owner" --format json --jq '.fields[] | select(.options) | .name as $n | .options[] | "\($n)|\(.name)"')"
    bad=0
    for k in BACKLOG READY IN_PROGRESS IN_REVIEW DONE; do
      printf '%s\n' "$f" | grep -qxF "$(conf STATUS_FIELD)|$(conf "STATUS_$k")" || { echo "missing: $(conf STATUS_FIELD) option '$(conf "STATUS_$k")' (STATUS_$k)"; bad=1; }
    done
    for k in PRIORITY_FIELD SIZE_FIELD; do
      printf '%s\n' "$f" | grep -q "^$(conf "$k")|" || echo "note: no '$(conf "$k")' field ($k); skip setting it"
    done
    [ "$bad" = 0 ] && echo "ok: board $owner/$num matches the config" || exit 1 ;;
  next)
    ready="$(conf STATUS_READY)"
    meta_load
    candidates="$(items_json ".items[] | select(.[$(jq_str "$(lc "$(conf STATUS_FIELD)")")] == $(jq_str "$ready") and .content.number != null and .content.repository == $(jq_str "$repo")) | .content.number")"
    for n in $candidates; do
      [ "$(open_blockers "$n")" = 0 ] || continue
      [ -z "$(claims "$n")" ] || continue
      echo "$n"; exit 0
    done
    echo "none: no Ready issue without an open blocker or a claim" >&2; exit 1 ;;
  claim)
    n="$2" token="${3:-agent-$(date +%s)-$RANDOM}"
    card="$(card_jq "$n" '"\(.id) \(.status // "")"')" st="${card#* }" iid="${card%% *}"
    [ "$st" = "$(conf STATUS_READY)" ] || { echo "error: #$n is '$st', not Ready; only Ready issues can be claimed" >&2; exit 1; }
    ob="$(open_blockers "$n")"
    [ "$ob" = 0 ] || { echo "error: #$n has $ob open blocker(s); never start a blocked ticket" >&2; exit 1; }
    [ -z "$(claims "$n")" ] || { echo "error: #$n already has a claim" >&2; exit 4; }
    gh api "repos/$repo/issues/$n/comments" -f body="Claimed by agent \`$token\`. <!-- claim:$token -->" >/dev/null
    sleep 3
    first="$(claims "$n" | head -n 1 | cut -d' ' -f2)"
    if [ "$first" != "$token" ]; then
      for id in $(claims "$n" | awk -v t="$token" '$2 == t { print $1 }'); do gh api -X DELETE "repos/$repo/issues/comments/$id" >/dev/null; done
      echo "error: #$n was claimed first by $first; claim withdrawn" >&2; exit 4
    fi
    set_field "$iid" "$(conf STATUS_FIELD)" "$(conf STATUS_IN_PROGRESS)" >/dev/null
    gh issue edit "$n" --repo "$repo" --add-assignee @me >/dev/null
    [ "$(card_status "$n")" = "$(conf STATUS_IN_PROGRESS)" ] || { echo "error: #$n did not move to In progress" >&2; exit 1; }
    [ "$(claims "$n" | head -n 1 | cut -d' ' -f2)" = "$token" ] || { echo "error: #$n claim lost on re-check" >&2; exit 4; }
    echo "$token" ;;
  claims) claims "$2" ;;
  release)
    [ $# -ge 3 ] || { echo "usage: release <issue> <token> [status]" >&2; exit 2; }
    for id in $(claims "$2" | awk -v t="$3" '$2 == t { print $1 }'); do gh api -X DELETE "repos/$repo/issues/comments/$id" >/dev/null; done
    gh issue edit "$2" --repo "$repo" --remove-assignee @me >/dev/null || true
    bash "$0" status "$2" "${4:-ready}" ;;
  promote)
    blocked="$(gh api "repos/$repo/issues/$2/dependencies/blocking" --jq '.[] | select(.state=="open") | .number')"
    [ -n "$blocked" ] || { echo "nothing to promote: #$2 blocks no open issue"; exit 0; }
    # Read the board once: one GraphQL listing costs far more than every REST call below together.
    sk="$(jq_str "$(lc "$(conf STATUS_FIELD)")")" pk="$(jq_str "$(lc "$(conf PRIORITY_FIELD)")")" zk="$(jq_str "$(lc "$(conf SIZE_FIELD)")")"
    meta_load
    cards="$(items_json \
      ".items[] | select(.content.number != null and .content.repository == $(jq_str "$repo")) | \"\(.content.number)|\(.[$sk] // \"\")|\(.[$pk] // \"\")|\(.[$zk] // \"\")|\(.id)\"")"
    pid="" ready_ids=""
    for b in $blocked; do
      row="$(printf '%s\n' "$cards" | awk -F'|' -v n="$b" '$1 == n')"
      if [ -z "$row" ]; then echo "#$b stays: not on the board"; continue; fi
      IFS='|' read -r _ st pr sz iid <<<"$row"
      if [ "$st" != "$(conf STATUS_BACKLOG)" ]; then echo "#$b stays: it is '$st'"; continue; fi
      if [ -z "$pr" ] || [ -z "$sz" ]; then echo "#$b stays: no priority or size, so not groomed"; continue; fi
      ob="$(open_blockers "$b")"
      if [ "$ob" != 0 ]; then echo "#$b stays: $ob open blocker(s)"; continue; fi
      if gh api "repos/$repo/issues/$b" --jq '.labels[].name' | grep -qxE 'idea|needs-human'; then
        echo "#$b stays: labelled idea or needs-human"; continue
      fi
      if [ -z "$pid" ]; then pid="$(project_id)"; ready_ids="$(field_ids "$(conf STATUS_FIELD)" "$(conf STATUS_READY)")"; fi
      gh project item-edit --project-id "$pid" --id "$iid" \
        --field-id "${ready_ids%% *}" --single-select-option-id "${ready_ids#* }" >/dev/null
      echo "#$b -> Ready"
    done ;;
  pr)
    gh pr list --repo "$repo" --state open --search "$2 in:body" --json number,headRefName,closingIssuesReferences \
      --jq ".[] | select([.closingIssuesReferences[].number] | index($2)) | \"\(.number) \(.headRefName) open\"" ;;
  budget)
    min="$(conf GITHUB_MIN_REMAINING)"
    read -r cr cz gr gz <<<"$(gh api rate_limit --jq '.resources | "\(.core.remaining) \(.core.reset) \(.graphql.remaining) \(.graphql.reset)"')"
    now="$(date +%s)" wait=0
    [ "$cr" -ge "$min" ] || wait=$((cz - now))
    if [ "$gr" -lt "$min" ] && [ $((gz - now)) -gt "$wait" ]; then wait=$((gz - now)); fi
    if [ "$wait" -gt 0 ]; then echo "$wait"; echo "low: core=$cr graphql=$gr (min $min); wait ${wait}s" >&2; exit 3; fi
    echo "ok: core=$cr graphql=$gr (min $min)" ;;
  *) sed -n '2,33p' "$0"; exit 2 ;;
esac
