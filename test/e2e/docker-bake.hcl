# The end-to-end tests' images, built side by side in CI with a build cache kept between runs (GitHub's cache, one
# scope per image), loaded into Docker for test/e2e/setup.sh (E2E_PREBUILT). Not angband-web's: its content is
# compiled apart (make web-content). Locally, setup.sh builds them itself.
#
# PROGRAMS, when set, is a directory of the Go programs compiled once (test/e2e/programs.sh): it takes the place of
# the six Go Dockerfiles' build stage (a named context replaces the stage of that name), so their final stage, the
# release's, copies them from there. Unset, each Dockerfile compiles its own.
variable "PROGRAMS" {
  default = ""
}
group "default" {
  targets = ["authz", "cache", "controller", "users", "api", "fake-upstream", "agent", "agent-broken", "agent-harness"]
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
  context  = "."
  contexts = PROGRAMS == "" ? {} : { build = PROGRAMS }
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

# The agents: the published base + the tests' probes.
target "agent" {
  context    = "images/angband-e2e-agent"
  target     = "e2e"
  tags       = ["angband-e2e-agent:e2e"]
  cache-from = cache("agent").from
  cache-to   = cache("agent").to
}

# angband check's negative controls (T88): small layers on the e2e target.
target "agent-broken" {
  name       = "agent-broken-${which}"
  matrix     = { which = ["contract", "version", "trust"] }
  context    = "images/angband-e2e-agent"
  target     = "broken-${which}"
  tags       = ["angband-e2e-agent-broken-${which}:e2e"]
  cache-from = cache("agent").from
}

# Other harnesses than claude's, and the image contract's first version (T161, T166).
target "agent-harness" {
  name       = "agent-${which}"
  matrix     = { which = ["harness-antigravity", "harness-both", "version-1"] }
  context    = "images/angband-e2e-agent"
  target     = "${which}"
  tags       = ["angband-e2e-agent-${which}:e2e"]
  cache-from = cache("agent").from
}
