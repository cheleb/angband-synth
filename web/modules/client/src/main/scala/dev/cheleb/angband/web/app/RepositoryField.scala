package dev.cheleb.angband.web.app

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.http.endpoints.RepositoryEndpoint
import dev.cheleb.angband.web.onboarding.{Owners, RepositoryUse}
import dev.cheleb.ziotapir.*
import dev.cheleb.ziotapir.laminar.*
import zio.*

/**
 * Which repository: its organization, among those granted to the user, and its
 * name, among those Angband reaches there or typed. Once it's chosen,
 * angband-api says whether they may use it (plans/granted-organizations.md):
 * only to say so early, as what they do next is checked again.
 */
object RepositoryField:

  /**
   * In the list: an organization that isn't there. No login has a space.
   */
  private val another = "another one"

  private val listOfNames = "repository-names"

  /**
   * What is asked about: a repository, and an agent's profile.
   */
  private type Choice = (String, Option[String])

  /**
   * `repository` is owner/name, or empty until both are known. `profile` is the
   * agent's; without one, the repository is to be put up.
   */
  def apply(repository: Var[String], help: String, profile: Option[Var[String]] = None): HtmlElement =
    val found  = Var(Option.empty[Owners])
    val error  = Var(Option.empty[String])
    val chosen = Var("")
    val typed  = Var("")
    val name   = Var("")
    val owner  = chosen.signal.combineWith(typed.signal).map((c, t) => if c == another then t.trim else c)
    // Whose repositories are listed: not at each key of an organization's name.
    val listed  = Var("")
    val names   = Var(List.empty[String])
    val unread  = Var(Option.empty[String])
    val asked   = Var(Option.empty[Choice])
    val answer  = Var(Option.empty[Either[String, String]])
    val profils = profile.fold(Val(None))(_.signal.map(Some(_)))

    def list(of: String): Unit =
      names.set(Nil)
      unread.set(None)
      if of.nonEmpty then
        RepositoryEndpoint
          .ofOwner(of)
          .map(all => if listed.now() == of then names.set(all))
          .catchAll(failure =>
            ZIO.succeed(if listed.now() == of then unread.set(Some(ActionButton.messageOf(failure))))
          )
          .run

    // Asked again after a refusal: what it's about may have been put right meanwhile.
    def check(): Unit =
      val now = (repository.now(), profile.map(_.now()))
      if now._1.isEmpty then asked.set(None)
      else if !asked.now().contains(now) || answer.now().exists(_.isLeft) then
        asked.set(Some(now))
        answer.set(None)
        RepositoryEndpoint
          .access((now._1, if profile.isDefined then RepositoryUse.Agent else RepositoryUse.Declaration, now._2))
          .map(full => Right(full.repository))
          .catchAll(failure => ZIO.succeed(Left(ActionButton.messageOf(failure))))
          .map(said => if asked.now().contains(now) then answer.set(Some(said)))
          .run

    // Picked in the list, or its organization changed under it. What is being typed waits for the field to be left.
    var before               = ""
    def changed(now: String) =
      val written = now.dropWhile(_ != '/').drop(1)
      if names.now().contains(written) || (written == before && chosen.now() != another) then check()
      before = written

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
      chosen.signal.changes.filter(_ != another) --> listed.writer,
      listed.signal.changes.distinct --> (list(_)),
      repository.signal.changes.distinct --> (changed(_)),
      profils.changes.distinct --> (_ => check()),
      ActionButton.errorText(error.signal),
      child.maybe <-- found.signal.combineWith(error.signal).map {
        case (None, None)                  => Some(p("Asking for the organizations"))
        case (Some(Owners(Nil, false)), _) =>
          Some(p(cls := "bad-text", "No organization is granted to you: ask an admin."))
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
            input(
              cls := "scene-field",
              controlled(value <-- typed.signal, onInput.mapToValue --> typed.writer),
              onBlur --> { _ =>
                listed.set(typed.now().trim)
                check()
              }
            )
          )
        )
      ),
      Forms.field(
        "Repository",
        input(
          cls          := "scene-field",
          placeholder  := "name",
          listId       := listOfNames,
          autoComplete := "off",
          controlled(
            value <-- name.signal,
            onInput.mapToValue.map(short(_, found.now())) --> { (o, n) =>
              o.foreach(chosen.set)
              name.set(n)
            }
          ),
          onBlur --> (_ => check())
        ),
        dataList(idAttr := listOfNames, children <-- names.signal.map(_.map(n => option(value := n)))),
        small(help)
      ),
      child.maybe <-- unread.signal.map(
        _.map(why => p(cls := "agent-facts", s"Its repositories can't be listed ($why): write the name."))
      ),
      // Always there, so that what follows doesn't move under a click that leaves the field.
      p(
        cls  := "repository-access",
        role := "status",
        cls("bad-text") <-- answer.signal.map(_.exists(_.isLeft)),
        child.text <-- asked.signal
          .combineWith(answer.signal, repository.signal, profils)
          .map {
            case (Some((r, p)), said, now, with_) if r == now && p == with_ =>
              said match
                case None                            => s"Asking GitHub about $r"
                case Some(Left(why))                 => why.capitalize
                case Some(Right(full)) if p.nonEmpty => s"You may start an agent on $full."
                case Some(Right(full))               => s"You may put $full up."
            case _ => ""
          }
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
