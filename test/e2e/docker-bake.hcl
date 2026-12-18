# The end-to-end tests' images, built side by side in CI with a build cache kept between runs (GitHub's cache, one
# scope per image), loaded into Docker for test/e2e/setup.sh (E2E_PREBUILT). Not angband-web's: its content is
# compiled apart (make web-content). Locally, setup.sh builds them itself.
group "default" {
  targets = ["authz", "cache", "controller", "users", "api", "fake-upstream", "agent", "agent-broken"]
}

# Two jobs write the same scopes: a write that fails is no reason to fail the build.
function "cache" {
  params = [scope]
  result = {
    from = ["type=gha,scope=e2e-${scope}"]
    to   = ["type=gha,scope=e2e-${scope},mode=max,ignore-error=true"]
  }
}

target "go" {
  context = "."
}

target "authz" {
  inherits   = ["go"]
  dockerfile = "images/angband-authz/Dockerfile"
  tags       = ["angband-authz:e2e"]
  cache-from = cache("authz").from
  cache-to   = cache("authz").to
}

target "cache" {
  inherits   = ["go"]
  dockerfile = "images/angband-cache/Dockerfile"
  tags       = ["angband-cache:e2e"]
  cache-from = cache("cache").from
  cache-to   = cache("cache").to
}

target "controller" {
  inherits   = ["go"]
  dockerfile = "images/angband-controller/Dockerfile"
  tags       = ["angband-controller:e2e"]
  cache-from = cache("controller").from
  cache-to   = cache("controller").to
}

target "users" {
  inherits   = ["go"]
  dockerfile = "images/angband-users/Dockerfile"
  tags       = ["angband-users:e2e"]
  cache-from = cache("users").from
  cache-to   = cache("users").to
}

target "api" {
  inherits   = ["go"]
  dockerfile = "images/angband-api/Dockerfile"
  tags       = ["angband-api:e2e"]
  cache-from = cache("api").from
  cache-to   = cache("api").to
}

target "fake-upstream" {
  inherits   = ["go"]
  dockerfile = "images/angband-fake-upstream/Dockerfile"
  tags       = ["angband-fake-upstream:e2e"]
  cache-from = cache("fake").from
  cache-to   = cache("fake").to
}

# images/agent without claude.
target "agent" {
  context    = "images/agent"
  target     = "e2e"
  tags       = ["angband-e2e-agent:e2e"]
  cache-from = cache("agent").from
  cache-to   = cache("agent").to
}

# angband check's negative controls (T88): small layers on the e2e target.
target "agent-broken" {
  name       = "agent-broken-${which}"
  matrix     = { which = ["contract", "version", "trust"] }
  context    = "images/agent"
  target     = "broken-${which}"
  tags       = ["angband-e2e-agent-broken-${which}:e2e"]
  cache-from = cache("agent").from
}
