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
set -euo pipefail

cfg="$(dirname "$0")/../../git-workflow/scripts/workflow-config.sh"
conf() { bash "$cfg" get "$1" 2>/dev/null || { echo "error: $1 is not set; run: bash $cfg show" >&2; exit 2; }; }

repo="$(conf REPO)" owner="$(conf PROJECT_OWNER)" num="$(conf PROJECT_NUMBER)"
lc() { printf '%s' "$1" | tr '[:upper:]' '[:lower:]'; }
jq_str() { printf '"%s"' "$(printf '%s' "$1" | sed 's/[\\"]/\\&/g')"; } # a jq string literal

items_json() { gh project item-list "$num" --owner "$owner" --limit 1000 --format json; }
project_id() { gh project view "$num" --owner "$owner" --format json --jq .id; }

item_id() { # <card> -> PVTI_ id
  case "$1" in
    PVTI_*) echo "$1" ;;
    *) local id; id="$(gh project item-list "$num" --owner "$owner" --limit 1000 --format json \
         --jq ".items[] | select(.content.number==$1 and .content.repository==$(jq_str "$repo")) | .id")"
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
  local out
  out="$(gh project field-list "$num" --owner "$owner" --format json --jq \
    ".fields[] | select(.name==$(jq_str "$1")) | .id + \" \" + ((.options // [])[] | select(.name==$(jq_str "$2")) | .id)")"
  [ -n "$out" ] || { echo "error: no option '$2' in field '$1'. See: board.sh fields" >&2; exit 1; }
  echo "$out"
}

set_field() { # <card> <field name> <option name>
  local item ids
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

case "${1:-}" in
  list)
    filter="select(.[$(jq_str "$(lc "$(conf STATUS_FIELD)")")] != $(jq_str "$(conf STATUS_DONE)"))"
    [ "${2:-}" = --all ] && filter="."
    gh project item-list "$num" --owner "$owner" --limit 1000 --format json --jq ".items[] | $filter | $(row_jq)" ;;
  show)
    i="$(item_id "$2")"
    gh project item-list "$num" --owner "$owner" --limit 1000 --format json \
      --jq ".items[] | select(.id==$(jq_str "$i")) | $(row_jq)" ;;
  body)
    case "$2" in
      PVTI_*) gh project item-list "$num" --owner "$owner" --limit 1000 --format json \
                --jq ".items[] | select(.id==$(jq_str "$2")) | \"# \\(.title)\n\n\\(.content.body)\"" ;;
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
  *) sed -n '2,22p' "$0"; exit 2 ;;
esac
