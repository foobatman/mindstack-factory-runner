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
