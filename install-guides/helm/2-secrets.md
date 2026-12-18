# 2. The secrets

The real credentials live in OpenBao, in the cluster. External Secrets copies what's needed, where it's needed. No secret goes in
git, in a values file or on a command line. [Back to the steps](README.md)

## 1. GitHub's two apps

Their names are close, and they do different things.

| | The **GitHub App** | The **OAuth app** |
|---|---|---|
| Does | gives agents tokens for your repositories | says who is signing in |
| Create it under | *Settings, Developer settings, GitHub Apps* | *Settings, Developer settings, OAuth Apps* |
| Settings | Webhook: untick *Active*. Repository permissions: *Contents* and *Pull requests*, both *Read and write* | *Redirect URI*: `https://<web host>/login/callback`, exactly. Tick *Enable Device Flow* |
| Then | *Install App*, on chosen repositories. *Generate a private key* | *Generate a new client secret*: shown once |
| In your values | `clientId` and `installationId` (the number ending the installation's URL), in the catalog | `api.github.clientId` |
| In the store | the private key | the client secret |

For an organization's apps, start from the organization's *Settings*. Step by step: [the GitHub App](../../docs/onboard-organization.md). More: [how its tokens are made](../../docs/guide/04-credential-sources.md),
[the OAuth app](../../docs/guide/16-web.md#the-github-oauth-app-step-by-step).

## 2. OpenBao

```sh
kubectl create namespace openbao
kubectl apply -f deploy/secret-store/store-tls.yaml
kubectl -n openbao wait certificate openbao-tls --for=condition=Ready --timeout=120s

helm repo add openbao https://openbao.github.io/openbao-helm
helm repo add external-secrets https://charts.external-secrets.io
helm repo update openbao external-secrets

helm install openbao openbao/openbao --version 0.30.8 --namespace openbao -f deploy/secret-store/openbao.values.yaml
kubectl -n openbao wait pod/openbao-0 --for=jsonpath='{.status.phase}'=Running --timeout=300s

scripts/store.sh init
scripts/store.sh setup --env $ENV --egress-namespace angband-egress
```

**Check:** `scripts/store.sh status` says `initialized true, sealed false`.

- The pod is `0/1` until `init` opens ("unseals") the store: that's normal.
- **Back up `~/.config/angband-store/<kube context>/` now**, somewhere safe. It holds the unseal key. Without it, the data is lost.
- **After each restart of its pod, the store is sealed again:** `scripts/store.sh unseal`, by hand
  ([what to do about it](production.md#the-store)).

## 3. External Secrets

Three times the same chart: each release may read Secrets in one namespace only.

```sh
helm install external-secrets external-secrets/external-secrets --version 2.15.0 \
  --namespace external-secrets --create-namespace -f deploy/secret-store/external-secrets.values.yaml --wait
for r in users web; do
  helm install external-secrets-$r external-secrets/external-secrets --version 2.15.0 \
    --namespace external-secrets -f deploy/secret-store/external-secrets-$r.values.yaml --wait
done
```

**Check:** `kubectl -n external-secrets get deploy` shows four, all `1/1`. The three releases are always upgraded together.

If your cluster already has External Secrets, the CRDs are shared: the versions must agree. We haven't tried the two side by side.

## 4. The values

With `-`, the script asks for the value and doesn't show it.

```sh
scripts/store.sh put --env $ENV ANTHROPIC_API_KEY -
scripts/store.sh import-app-key --env $ENV ~/Downloads/<the app's key>.pem       # the GitHub App's
scripts/store.sh put --env $ENV --api GITHUB_OAUTH_CLIENT_SECRET -               # the OAuth app's
openssl rand -hex 24 | scripts/store.sh put --env $ENV --web DATABASE_PASSWORD -  # once only; nobody needs to know it
```

**Check:**

```sh
scripts/store.sh status --env $ENV            # ANTHROPIC_API_KEY
scripts/store.sh status --env $ENV --api      # GITHUB_OAUTH_CLIENT_SECRET
scripts/store.sh status --env $ENV --web      # DATABASE_PASSWORD
```

- **The GitHub App's key can't be read back** from the store, which only signs with it. Delete the `.pem` once an agent has worked; if
  the store is ever lost, generate a new one on GitHub.
- **Don't store `DATABASE_PASSWORD` again later:** PostgreSQL keeps the first one, and the web UI would be locked out.

## 5. Everything so far, checked

```sh
scripts/check-prereqs.sh --egress-namespace angband-egress --agents-namespaces angband-agents --keys ANTHROPIC_API_KEY
```

**Check:** every line is `OK`, **except two** about `angband-real-secrets`, which the chart makes on the next page. Without the monitoring,
add `--monitoring=false`.

Next: [Angband](3-angband.md)
