package dev.cheleb.angband.web.app.repository

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.app.HarnessLogo
import dev.cheleb.angband.web.app.UserPages.{chip, outside}
import dev.cheleb.angband.web.onboarding.*

object RepositoryParts:

  // Since step 15d a run is always its labeller's: runAs says which access it uses.
  def runAs(word: String): String = word match
    case RunAs.labeller            => "whoever puts the label on, on their own access"
    case RunAs.federated           => "whoever puts the label on, on the organization's access (if granted)"
    case RunAs.labellerOrFederated => "whoever puts the label on, on their own access (as labeller)"
    case other                     => other

  def chips(repository: Repository): List[HtmlElement] =
    val cluster = repository.up.fold(chip("", "down"))(_.state match
      case "watched" => chip("good", "up")
      case "idle"    => chip("busy", "up, without a trigger")
      case "refused" => chip("bad", "refused")
      case other     => chip("busy", other))
    val saved = repository.status match
      case Status.Changed      => Some(chip("busy", "changes waiting"))
      case Status.SomeoneElses => Some(chip("busy", "someone else's"))
      case _                   => None
    cluster :: saved.toList

  def declaredBy(up: Declared): String = up.declaredBy.fold("from Angband's configuration")(by => s"declared by $by")

  /**
   * Why it can't go down now.
   */
  def waiting(repository: String, issues: List[Int]): HtmlElement =
    p(
      cls := "agent-detail",
      "It can't go down while a run is going: ",
      issues.zipWithIndex.flatMap((n, i) =>
        List[Modifier[HtmlElement]](
          if i == 0 then "" else ", ",
          outside(s"https://github.com/$repository/issues/$n", s"issue $n")
        )
      ),
      "."
    )

  /** The profiles of its triggers' runs. */
  def profiles(settings: Settings): List[String] = settings.triggers.flatMap(profileOf(settings, _))

  private def profileOf(settings: Settings, trigger: Trigger) = trigger.profile.orElse(settings.profile)

  /** `harnesses`: by profile. */
  def settings(title: Option[String], settings: Settings, harnesses: Signal[Map[String, String]]): HtmlElement =
    div(
      cls := "repository-settings",
      title.map(h3(_)),
      Option.when(settings.triggers.isEmpty)(p(cls := "agent-facts", "No trigger: no label starts a run.")),
      settings.triggers.map(t =>
        dl(
          cls := "repository-trigger",
          dt("Label"),
          dd(t.label),
          dt("Command"),
          dd(pre(CommandText.show(t.command))),
          dt("Profile"),
          dd(
            profileOf(settings, t).getOrElse("none"),
            child.maybe <-- harnesses
              .map(of => profileOf(settings, t).flatMap(of.get))
              .distinct
              .map(_.map(h => span(" · ", HarnessLogo.named(h))))
          ),
          dt("Runs as"),
          dd(runAs(t.runAs))
        )
      )
    )
