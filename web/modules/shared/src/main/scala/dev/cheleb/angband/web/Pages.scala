package dev.cheleb.angband.web

/**
 * The pages besides the home page: the client's routes. The server answers each
 * with the same index.html, so that a link to one, or a reload, works.
 */
object Pages:
  val login    = "login"
  val register = "register"
  val profile  = "profile"
  val requests = "requests"

  /**
   * The list, and one agent's page under it: `agents/<name>`.
   */
  val agents = "agents"

  val all: List[String] = List(login, register, profile, requests, agents)
