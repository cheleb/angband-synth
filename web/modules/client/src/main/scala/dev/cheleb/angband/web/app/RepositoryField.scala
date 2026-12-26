package dev.cheleb.angband.web.app

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.http.endpoints.RepositoryEndpoint
import dev.cheleb.angband.web.onboarding.Owners
import dev.cheleb.ziotapir.*
import dev.cheleb.ziotapir.laminar.*
import zio.*

/**
 * Which repository: its organization, among those Angband can work in, and its
 * name.
 */
object RepositoryField:

  /**
   * In the list: an organization that isn't there. No login has a space.
   */
  private val another = "another one"

  /**
   * `repository` is owner/name, or empty until both are known.
   */
  def apply(repository: Var[String], help: String): HtmlElement =
    val found  = Var(Option.empty[Owners])
    val error  = Var(Option.empty[String])
    val chosen = Var("")
    val typed  = Var("")
    val name   = Var("")
    val owner  = chosen.signal.combineWith(typed.signal).map((c, t) => if c == another then t.trim else c)
    div(
      onMountCallback(_ =>
        RepositoryEndpoint
          .owners(())
          .map { all =>
            // Nothing to choose from: it's that one.
            chosen.set(all match
              case Owners(List(only), false) => only
              case Owners(Nil, true)         => another
              case _                         => "")
            found.set(Some(all))
          }
          .catchAll(failure => ZIO.succeed(error.set(Some(ActionButton.messageOf(failure)))))
          .run
      ),
      owner.combineWith(name.signal).map { (o, n) =>
        if o.isEmpty || n.trim.isEmpty then "" else s"$o/${n.trim}"
      } --> repository.writer,
      ActionButton.errorText(error.signal),
      child.maybe <-- found.signal.combineWith(error.signal).map {
        case (None, None)                  => Some(p("Asking for the organizations"))
        case (Some(Owners(Nil, false)), _) =>
          Some(p(cls := "bad-text", "No organization is ready: an admin onboards one."))
        case (Some(all), _) if all.owners.isEmpty => None
        case (Some(all), _)                       =>
          Some(
            Forms.field(
              "Organization",
              Forms.choice(
                Option.when(all.owners.sizeIs > 1 || all.others)("" -> "Choose one").toList ++
                  all.owners.map(o => o -> o) ++ Option.when(all.others)(another -> "Another one"),
                chosen
              )
            )
          )
        case _ => None
      },
      child.maybe <-- chosen.signal.map(c =>
        Option.when(c == another)(
          Forms.field(
            "The organization's name, on GitHub",
            input(cls := "scene-field", controlled(value <-- typed.signal, onInput.mapToValue --> typed.writer))
          )
        )
      ),
      Forms.field(
        "Repository",
        input(
          cls         := "scene-field",
          placeholder := "name",
          controlled(
            value <-- name.signal,
            onInput.mapToValue.map(short(_, found.now())) --> { (o, n) =>
              o.foreach(chosen.set)
              name.set(n)
            }
          )
        ),
        small(help)
      )
    )

  /**
   * People paste owner/name: its owner is chosen, when it's one of the list.
   */
  private def short(text: String, all: Option[Owners]): (Option[String], String) =
    val (before, after) = text.trim.span(_ != '/')
    all.toList.flatMap(_.owners).find(o => after.nonEmpty && o.equalsIgnoreCase(before)) match
      case Some(o) => (Some(o), after.drop(1))
      case None    => (None, text)
