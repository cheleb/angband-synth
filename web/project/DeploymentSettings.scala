object DeploymentSettings {

  //
  // Build mode, from the MOD environment variable:
  // - dev (default): ESModule, small modules, fast reload with Vite
  // - ESModule:      production bundle
  //
  val mode: String = sys.env.getOrElse("MOD", "dev")
}
