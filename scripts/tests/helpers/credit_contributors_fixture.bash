# Fixture builders for scripts/tests/credit-contributors.bats. Sourced, not run.
#
# pr_json <number> <login> <typename> <assoc> [issue specs...]
#   Prints one merged PR object in the shape fetch-pr-details produces. An empty
#   login gives a null author (a deleted account). Each issue spec is
#   number:login:typename:assoc[:owner/name]; the repo defaults to StyxWorks/charon.
#
# details_json <pr_json...>
#   Prints the JSON array that fetch-pr-details would collect. A literal "null"
#   argument stands for a PR that returned no data.

pr_json() {
  local number="$1" login="$2" typename="$3" assoc="$4" spec nodes="[]"
  shift 4
  local inum ilogin ityp iassoc irepo
  for spec in "$@"; do
    IFS=: read -r inum ilogin ityp iassoc irepo <<< "$spec"
    irepo="${irepo:-StyxWorks/charon}"
    nodes="$(jq -c --argjson n "$inum" --arg l "$ilogin" --arg t "$ityp" --arg a "$iassoc" --arg r "$irepo" \
      '. + [{number: $n, authorAssociation: $a,
             author: (if $l == "" then null else {login: $l, __typename: $t} end),
             repository: {nameWithOwner: $r}}]' <<< "$nodes")"
  done
  jq -cn --argjson n "$number" --arg l "$login" --arg t "$typename" --arg a "$assoc" --argjson nodes "$nodes" '
    {number: $n, merged: true, authorAssociation: $a,
     author: (if $l == "" then null else {login: $l, __typename: $t} end),
     closingIssuesReferences: {totalCount: ($nodes | length), nodes: $nodes}}'
}

details_json() {
  printf '%s\n' "$@" | jq -s '.'
}
