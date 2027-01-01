package dev.cheleb.angband.web.admin

import dev.cheleb.angband.web.Pages
import dev.cheleb.angband.web.agentimage.AgentImages
import dev.cheleb.angband.web.agentprofile.{AgentProfile, Status as ProfileStatus}
import dev.cheleb.angband.web.organizationrequest.WaitingOrganization

/**
 * What the admins' overview knows (plans/admin-ui.md): each list once it's
 * read, or why it couldn't be. None until its answer is there. `asking` are the
 * GitHub handles of those who asked to join on the web UI, `asked` the
 * organizations someone asks to onboard.
 */
final case class Overview(
  asking: Overview.Read[List[String]] = None,
  members: Overview.Read[List[Member]] = None,
  organizations: Overview.Read[List[GitHubOrganization]] = None,
  anthropic: Overview.Read[List[AnthropicOrganization]] = None,
  google: Overview.Read[List[GoogleProject]] = None,
  profiles: Overview.Read[List[AgentProfile]] = None,
  images: Overview.Read[AgentImages] = None,
  asked: Overview.Read[List[WaitingOrganization]] = None
):

  private def named: List[(String, Overview.Read[Any])] = List(
    "Who asks to join"            -> asking,
    "The users"                   -> members,
    "The organizations"           -> organizations,
    "The Anthropic organizations" -> anthropic,
    "The Google Cloud projects"   -> google,
    "The profiles"                -> profiles,
    "The agent images"            -> images,
    "The organizations asked for" -> asked
  )

  /** Every list has answered, well or not. */
  def complete: Boolean = named.forall(_._2.isDefined)

  /** The lists that couldn't be read: nothing is known of them. */
  def failures: List[(String, String)] =
    named.collect { case (what, Some(Left(why))) => what -> why }

  /**
   * Nothing needs an admin, and that's known: a list that is missing says
   * nothing good.
   */
  def allIsWell: Boolean = complete && failures.isEmpty && needs.isEmpty

  /** What needs an admin, the people first. */
  def needs: List[Overview.Need] =
    people ++ askedFor ++ badOrganizations ++ badLinks ++ badProviders ++ badImages ++ waitingProfiles

  /** How many there are of each, for the lists that were read. */
  def counts: List[String] =
    def count[A](read: Overview.Read[List[A]], one: String, many: String) =
      known(read).map(l => Overview.plural(l.size, one, many))
    val providers = for
      a <- known(anthropic)
      g <- known(google)
    yield Overview.plural(a.size + g.size, "AI provider", "AI providers")
    List(
      known(members).map(l => Overview.plural(l.count(_.state == "active"), "active user", "active users")),
      count(organizations, "organization", "organizations"),
      providers,
      known(images).map(l => Overview.plural(l.images.size, "agent image", "agent images")),
      count(profiles, "profile", "profiles")
    ).flatten

  private def known[A](read: Overview.Read[A]): Option[A]   = read.flatMap(_.toOption)
  private def all[A](read: Overview.Read[List[A]]): List[A] = known(read).getOrElse(Nil)

  private def people =
    // Those of the web UI, and those of `angband signup`, who are pending users.
    val waiting = (all(asking) ++ all(members).filter(_.state == "pending").map(_.github)).distinctBy(_.toLowerCase)
    Option
      .when(waiting.nonEmpty)(
        Overview.Need(
          if waiting.size == 1 then s"${waiting.head} asks to join" else s"${waiting.size} people ask to join",
          Option.when(waiting.size > 1)(waiting.mkString(", ")),
          Pages.users
        )
      )
      .toList

  private def askedFor =
    all(asked).map(r =>
      Overview.Need(
        s"${r.github} asks to onboard ${r.owner}",
        Some(if r.verified then "its owner, checked on GitHub" else "not verified: GitHub couldn't say"),
        Pages.organizations
      )
    )

  /**
   * One its onboarder has to make or install the App of isn't an admin's to
   * deal with, until they are too late.
   */
  private def badOrganizations =
    all(organizations)
      .filter(o => o.state != "ready" && o.state != "approved" && !(o.state == "installing" && o.onboarder.isDefined))
      .map(o =>
        Overview.Need(
          s"${o.owner}: ${o.state}",
          o.detail.orElse(
            Option.when(o.state == "expired")("its App wasn't made in time: accept its onboarder again, or remove it")
          ),
          s"${Pages.organizations}/${o.owner}"
        )
      )

  /**
   * An organization's link that doesn't work, unless it's its provider's own
   * state: that is said once, with who is linked to it.
   */
  private def badLinks =
    def said(name: String, providers: List[(String, String)]) =
      providers.exists((n, state) => n == name && state != "ready")
    def bad(
      o: GitHubOrganization,
      what: String,
      name: Option[String],
      state: String,
      detail: Option[String],
      providers: List[(String, String)]
    ) =
      name
        .filter(n => state != "ready" && !said(n, providers))
        .map(n => Overview.Need(s"${o.owner}: $what from $n: $state", detail, s"${Pages.organizations}/${o.owner}"))
    all(organizations).flatMap { o =>
      o.anthropic.flatMap(l =>
        bad(o, "Claude", l.name, l.state, l.detail, all(anthropic).map(a => a.name -> a.state))
      ) ++
        o.google.flatMap(l => bad(o, "Gemini", l.name, l.state, l.detail, all(google).map(p => p.name -> p.state)))
    }

  private def badProviders =
    def bad(what: String, name: String, state: String, detail: Option[String], linkedBy: List[String]) =
      Option.when(state != "ready")(
        Overview.Need(
          s"$what $name: $state",
          Some(
            (detail.toList ++ Option.when(linkedBy.nonEmpty)(s"linked by ${linkedBy.mkString(", ")}")).mkString("; ")
          )
            .filter(_.nonEmpty),
          Pages.aiProviders
        )
      )
    all(anthropic).flatMap(a => bad("Anthropic organization", a.name, a.state, a.detail, a.linkedBy)) ++
      all(google).flatMap(p => bad("Google Cloud project", p.name, p.state, p.detail, p.linkedBy))

  /**
   * Images refused, and those profiles name that aren't in the list, when that
   * keeps their agents from starting.
   */
  private def badImages =
    known(images).toList.flatMap { l =>
      l.images
        .filter(_.state == "refused")
        .map(i => Overview.Need(s"Agent image ${i.image}: refused", i.detail, Pages.agentImages)) ++
        l.unlisted
          .filter(_ => l.enforced)
          .map(u =>
            Overview.Need(
              s"Agent image ${u.image}: not in the list",
              Some(s"no agent starts with ${u.profiles.mkString(", ")}"),
              Pages.agentImages
            )
          )
    }

  private def waitingProfiles =
    all(profiles).flatMap { p =>
      val what = p.status match
        case ProfileStatus.Saved   => Some("saved, not applied")
        case ProfileStatus.Changed => Some("changes saved, not applied")
        case _                     => None
      what.map(w => Overview.Need(s"Profile ${p.name}: $w", p.saved.map(s => s"by ${s.savedBy}"), Pages.agentProfiles))
    }

object Overview:
  type Read[A] = Option[Either[String, A]]

  /** One line: what it is, why if known, and the page where it's dealt with. */
  final case class Need(what: String, why: Option[String], page: String)

  def plural(n: Int, one: String, many: String): String = s"$n ${if n == 1 then one else many}"
