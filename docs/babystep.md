# Baby steps: a manual test of the `angband` CLI

A manual end-to-end check of the CLI against a running cluster, one command at a time. The examples use the OrbStack
setup: context `orbstack`, agents' namespace `angband-spike`, and an agent for the repository
`AngbandSpike/angband-spike` (its name is `angband-spike`).

## 0. Start the agent

```sh
angband -n angband-spike up AngbandSpike/angband-spike
angband -n angband-spike status
```

Expect: `POD Ready`, `GRANT Accepted`, `EXPIRES` about 8h, `WORKSPACE Bound`.

`kubectl get agentgrants` shows `<invalid>` in the EXPIRES column. That's normal: the expiry is in the future, and
kubectl's age display can't show a future time. `angband status` shows the real value.

## 1. Global flags before or after the command

```sh
angband -n angband-spike status
angband status -n angband-spike
angband status --namespace=angband-spike
angband -n angband-spike                 # usage, exit code 2
angband --ttl 2h status                  # unknown command "--ttl": a command's own flags go after it
```

## 2. Rerunning `up` is safe

```sh
angband -n angband-spike up AngbandSpike/angband-spike
```

Expect: it resumes the same agent and changes nothing.

## 3. Exec, git and gh through the gateway

```sh
angband -n angband-spike exec angband-spike -T -- git status
angband -n angband-spike exec angband-spike -T -- git fetch
angband -n angband-spike exec angband-spike -T -- gh repo view
angband -n angband-spike exec angband-spike -T -- sh -c 'env | grep -E "TOKEN|ANTHROPIC"'
angband -n angband-spike exec angband-spike -T -- false; echo "exit $?"
```

Expect: `git fetch` and `gh` work, because the gateway swaps in the real token. The environment holds only
`ANGBAND_PH_…` placeholders. The last command prints `exit 1`, since the remote exit code becomes the CLI's.

## 4. Claude in the agent

```sh
angband -n angband-spike exec angband-spike -T -- claude -p "Remember the code word OKAPI."
angband -n angband-spike exec angband-spike -T -- claude -p --continue "What was the code word?"
angband -n angband-spike exec angband-spike -- claude
```

Expect: the second command answers OKAPI, because the conversation is kept in `HOME` on the workspace. The third
opens an interactive session in a terminal.

## 5. What angband-authz decided

```sh
angband -n angband-spike logs angband-spike --since 15m
angband -n angband-spike logs angband-spike -f
```

Expect: only this agent's decisions, with 0 denies. Run `-f` in a second pane while you rerun step 3.

## 6. Something the grant should refuse

```sh
angband -n angband-spike exec angband-spike -T -- curl -s -o /dev/null -w '%{http_code}\n' https://httpbin.org/get
```

Expect: a deny. `httpbin.org` is in the gateway's hosts but not in the `repo-rw` profile. Check that the deny shows up
in `logs`.

## 7. Extend the grant

```sh
angband -n angband-spike extend angband-spike --ttl 2h
angband -n angband-spike status angband-spike
```

Expect: `EXPIRES` about 2h.

## 8. The workspace survives a pod restart

```sh
angband -n angband-spike exec angband-spike -T -- sh -c 'echo hi > ~/marker'
kubectl -n angband-spike delete pod agent-angband-spike-0
angband -n angband-spike status angband-spike
angband -n angband-spike exec angband-spike -T -- sh -c 'cat ~/marker'
```

Expect: wait until `POD` is `Ready` again, then `cat` prints `hi`.

## 9. Teardown (last: it deletes the workspace)

```sh
angband -n angband-spike down angband-spike     # answer n
angband -n angband-spike down angband-spike     # answer y
kubectl -n angband-spike get sts,pod,pvc,agentgrant | grep angband-spike
```

Expect: the first `down` says `nothing deleted`. After the second, `kubectl` lists nothing for the agent within a
few seconds. Use `--keep-workspace` to keep the clone and `HOME`.
