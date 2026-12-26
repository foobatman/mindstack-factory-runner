# blocked succeeds only if a request did not get through: curl got no HTTP reply
# at all, or the reply is the microsandbox filter's own refusal. Any other reply,
# including a site's own 403, means the request reached something.
blocked() {
  local out rc code body
  out=$(curl -sS --max-time "${MAX_TIME:-8}" -w '\n%{http_code}' "$@")
  rc=$?
  code=${out##*$'\n'}
  body=${out%$'\n'*}
  if [ "$rc" -ne 0 ] && [ "$code" = 000 ]; then return 0; fi
  local denied='^\{"code":"network_policy_denied","domain":"[^"]*","message":"Request blocked by network policy\."\}$'
  if [ "$rc" -eq 0 ] && [ "$code" = 403 ] && [[ $body =~ $denied ]]; then return 0; fi
  echo "not blocked: HTTP $code, curl exit $rc, $*: ${body:0:200}"
  return 1
}

# unresolved succeeds only if the filter itself answered that the name does not
# exist. Pass a name that really exists, so that this answer cannot have come
# from the internet. No answer at all also fails: it proves nothing.
unresolved() {
  local out status
  out=$(dig +tries=1 +time="${MAX_TIME:-8}" "$@" 2>&1)
  status=$(sed -n 's/.*->>HEADER<<-.*status: \([A-Z]*\),.*/\1/p' <<<"$out")
  if [ "$status" = NXDOMAIN ]; then return 0; fi
  echo "lookup not refused: ${status:-no answer}, $*: ${out:0:300}"
  return 1
}
