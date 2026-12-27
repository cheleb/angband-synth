# 4. First use

As a person listed in your values' `users`, not as an admin: none of this needs `kubectl`. [Back to the steps](README.md)

## 1. In a browser

Open `https://<web.host>` and sign in with GitHub. With Angband's own CA the browser warns: accept it for this site only
([why not add the CA to your machine](../../docs/installation.md#11-the-first-login)).

**If it fails:** [the causes, by message](../../docs/guide/16-web.md#when-it-doesnt-work). Most often, the redirect URI on GitHub isn't
exactly the one in your values.

## 2. With the CLI

```sh
go install github.com/cheleb/angband-synth/cmd/angband@<the commit you installed>
angband login --api https://<api.host> --ca angband-ca.crt     # prints a code to type on github.com/login/device
```

`angband-ca.crt` is the file from [page 3](3-angband.md#4-the-names). With a public certificate, leave `--ca` out. With `api.internal`,
[through a port-forward](../../docs/guide/15-api.md#keeping-it-inside-the-cluster).

## 3. A first agent

```sh
angband users organizations <you> <owner> grant         # as an admin: the organizations each user works in, yours too
angband up <owner/repo>                                 # one the GitHub App is installed on, and listed in the catalog
angband check <agent>                                   # every rule: pass
angband exec <agent> -- git ls-remote origin            # GitHub, through the gateway
angband exec <agent> -- claude -p "Say hello"           # Anthropic, through the gateway
angband exec <agent> -- env | grep ANGBAND_PH           # what the agent holds: placeholders
angband logs <agent>                                    # every request, allowed or denied, and why
angband down <agent>
```

| What you see | What to look at |
|--------------|-----------------|
| `an admin hasn't granted you …` | the first command above, run by an admin (`api.admins`) |
| `credential unavailable for secret GITHUB_APP_RW` | `kubectl -n angband-egress logs deploy/angband-authz \| grep '"deny"'`: its `detail` has GitHub's answer. `Integration not found`: the client ID or the key isn't this app's |
| `Angband's GitHub App has no access to …`, or GitHub refuses the token (the deny's `detail`) | the App's installation, on GitHub: add the repository there |
| `invalid x-api-key` | the Anthropic key in the store: `scripts/store.sh put` again |
| `trust: curl FAIL … timed out` | a slow link, not a trust problem. Run the check again |

## 4. The others

- **More people:** they ask to join on the web UI, and an admin (`api.admins`) approves them there.
- **More repositories:** [three places to change](../../docs/onboard-new-repo.md). Your catalog is in your values, not applied by hand.
- **Issues that start agents by themselves:** [triggers](../../docs/guide/13-triggers.md#setting-it-up).
- **Day to day:** [operations](../../docs/guide/09-operations.md) and the [cheatsheet](../../docs/cheatsheet.md).
