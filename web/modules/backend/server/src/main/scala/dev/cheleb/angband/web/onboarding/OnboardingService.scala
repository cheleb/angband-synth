package dev.cheleb.angband.web.onboarding

import dev.cheleb.angband.web.angbandapi.*
import dev.cheleb.angband.web.domain.errors.*
import dev.cheleb.angband.web.domain.onboarding.{Onboarding, OnboardingPort, Settings as SavedSettings}
import dev.cheleb.angband.web.domain.session.Session
import dev.cheleb.angband.web.session.{Accounts, Admins, Failures}
import io.scalaland.chimney.dsl.*
import zio.*

import java.util.UUID
import scala.util.Try

/**
 * Repositories: saved here first, then up or down
 * (plans/phase-8-api-and-web.md, step 10b). What is up is angband-api's: each
 * call goes there as the person, and the API checks them. Here, it's only
 * decided who sees and changes what was saved.
 *
 * A row is what waits, and goes once it's applied (plans/drafts-only.md). Two
 * systems, so no transaction: each change writes what must not be lost first,
 * and a stop half way leaves a row that says what is up already, which the next
 * list drops.
 */
trait OnboardingService:
  def list(session: Session): Task[List[Repository]]
  def add(session: Session, repository: NewRepository): Task[Unit]
  def change(session: Session, id: UUID, settings: Settings): Task[Unit]

  /**
   * `seen`: what they were shown to be up, and mean to replace.
   */
  def up(session: Session, id: UUID, seen: Option[Settings]): Task[Unit]
  def down(session: Session, repository: String): Task[Unit]
  def forget(session: Session, id: UUID): Task[Unit]

final class OnboardingServiceLive private (angband: AngbandClient, saved: OnboardingPort) extends OnboardingService:

  import OnboardingServiceLive.*

  override def list(session: Session): Task[List[Repository]] =
    for
      viewer <- viewing(session)
      // In this order. Down's row outlives the object: read after it, that row would look like what is up still.
      rows   <- saved.list(Option.unless(viewer.admin)(viewer.user.id))
      up     <- declared(viewer)
      applied = rows.filter(row => up.exists(d => d.isFor(row) && viewer.owns(row, d) && same(row, d)))
      _      <- ZIO.foreachDiscard(applied)(drop)
    yield
      val waiting   = rows.filterNot(applied.contains)
      val here      = waiting.map(row => viewer.view(row, up.find(_.isFor(row))))
      val elsewhere = up
        .filter(d => viewer.admin || viewer.declared(d))
        // The configuration's is told on the rows of those who saved it too.
        .filterNot(d => waiting.exists(row => d.isFor(row) && (d.declaredBy.isEmpty || viewer.owns(row, d))))
        .map(d => Repository(d.repository, viewer.declared(d), None, Some(upOf(d))))
      (here ++ elsewhere).sortBy(r => (r.repository.toLowerCase, !r.mine))

  override def add(session: Session, repository: NewRepository): Task[Unit] =
    for
      user     <- active(session)
      name     <- repositoryName(repository.repository)
      settings <- tidy(repository.settings)
      // One we wouldn't save isn't kept: applying then asks first.
      from  <- ZIO.foreach(repository.startedFrom)(tidy).orElseSucceed(None)
      id    <- Random.nextUUID
      now   <- Clock.currentDateTime
      added <- saved.add(Onboarding(id, name, settings, user.id, now, now, from))
      _     <- ZIO.unless(added)(ZIO.fail(ConflictException(s"You have $name already, or changes to it, waiting")))
    yield ()

  override def change(session: Session, id: UUID, settings: Settings): Task[Unit] =
    for
      user    <- active(session)
      row     <- mine(user, id)
      wanted  <- tidy(settings)
      now     <- Clock.currentDateTime
      changed <- saved.change(row.id, wanted, now)
      _       <- ZIO.unless(changed)(ZIO.fail(gone))
    yield ()

  override def up(session: Session, id: UUID, seen: Option[Settings]): Task[Unit] =
    for
      user <- Accounts.user(session)
      row  <- mine(user, id)
      up   <- declared(user).map(_.find(_.isFor(row)))
      _    <- up match
             case None                                          => declare(user, row)
             case Some(d) if d.declaredBy.contains(user.github) =>
               val now   = upOf(d).settings
               val known = row.startedFrom.map(_.transformInto[Settings]) ++ seen
               if known.exists(_.sameAs(now)) || same(row, d) then applyTo(user, d, row)
               else
                 ZIO.fail(
                   ConflictException(
                     s"What is up for ${d.repository} changed since you began: look at both, then apply"
                   )
                 )
             case Some(d) => ZIO.fail(ConflictException(s"${d.repository} is up already: ${whose(d)}"))
      _ <- ZIO.logInfo(s"repository ${row.repository}: put up by ${user.id}")
      _ <- applied(row)
    yield ()

  /**
   * It's up: the row has nothing more to say, unless they changed it meanwhile.
   * Those changes then begin from what was just applied.
   */
  private def applied(row: Onboarding): UIO[Unit] =
    saved
      .forgetUnchanged(row.id, row.changedAt)
      .flatMap(gone => ZIO.unless(gone)(saved.startFrom(row.id, row.settings)))
      .unit
      .catchAll(why => ZIO.logWarning(s"repository ${row.repository}: up, and its row stays: ${why.getMessage}"))

  /**
   * A row that says what is up already: from before rows went, or a change
   * stopped half way. Not if it was changed since it was read.
   */
  private def drop(row: Onboarding): UIO[Unit] =
    saved
      .forgetUnchanged(row.id, row.changedAt)
      .unit
      .catchAll(why => ZIO.logWarning(s"repository ${row.repository}: its row stays: ${why.getMessage}"))

  /**
   * Its settings are its declarer's to put up again, whoever puts it down;
   * changes that waited are kept instead. Down already is as good: another tab,
   * or the command line.
   */
  override def down(session: Session, repository: String): Task[Unit] =
    for
      viewer <- viewing(session)
      up     <- declared(viewer).map(_.find(_.repository.equalsIgnoreCase(repository.trim)))
      _      <- ZIO.foreachDiscard(up)(d =>
             for
               _     <- ZIO.unless(viewer.admin || viewer.declared(d))(ZIO.fail(gone))
               owner <- ZIO
                          .fromOption(d.declaredBy.flatMap(viewer.idOf))
                          .orElseFail(ConflictException(s"${d.repository} can't go down from here: ${whose(d)}"))
               keep = Random.nextUUID.zip(Clock.currentDateTime).flatMap { (id, now) =>
                        val settings = upOf(d).settings.transformInto[SavedSettings]
                        saved.keep(Onboarding(id, d.repository, settings, owner, now, now))
                      }
               _ <- keep
               _ <- remove(viewer.user, d)
               // Again: a list read meanwhile took the row for one already applied, and may have dropped it, or be about to.
               _ <- keep
               _ <- ZIO.logInfo(s"repository ${d.repository}: put down by ${viewer.user.id}")
             yield ()
           )
    yield ()

  override def forget(session: Session, id: UUID): Task[Unit] =
    for
      viewer <- viewing(session)
      row    <- visible(viewer, id)
      _      <- saved.forget(row.id)
    yield ()

  private def declare(user: Session.OfUser, row: Onboarding) =
    triggersOf(row).flatMap(triggers =>
      angband
        .declareRepository(user.token.value, RepositoryDeclaration(row.repository, row.settings.profile, triggers))
        .mapError(Failures.toBrowser)
    )

  private def applyTo(user: Session.OfUser, up: DeclaredRepository, row: Onboarding) =
    val (owner, repo) = ownerAndName(up.repository)
    triggersOf(row).flatMap(triggers =>
      angband
        .updateRepository(user.token.value, owner, repo, RepositoryTriggers(row.settings.profile, triggers))
        .mapError(Failures.toBrowser)
    )

  /**
   * Down already is as good: another tab, or the command line.
   */
  private def remove(user: Session.OfUser, up: DeclaredRepository) =
    val (owner, repo) = ownerAndName(up.repository)
    angband
      .removeRepository(user.token.value, owner, repo)
      .catchSome { case ApiFailure.Refused(problem) if problem.status == 404 => ZIO.unit }
      .mapError(Failures.toBrowser)

  private def declared(viewer: Viewer): Task[List[DeclaredRepository]] = declared(viewer.user)

  private def declared(user: Session.OfUser): Task[List[DeclaredRepository]] =
    angband.repositories(user.token.value).mapError(Failures.toBrowser)

  private def viewing(session: Session): Task[Viewer] =
    for
      user     <- Accounts.user(session)
      everyone <- Admins.users(angband, user)
    yield Viewer(user, everyone.map(_.map(u => u.id -> u.github).toMap))

  /**
   * What only touches our database asks angband-api too: a suspended user's
   * session lasts until it's told.
   */
  private def active(session: Session): Task[Session.OfUser] =
    Accounts.user(session).tap(user => angband.me(user.token.value).mapError(Failures.toBrowser))

  private def visible(viewer: Viewer, id: UUID): Task[Onboarding] =
    saved.find(id).map(_.filter(row => viewer.admin || row.addedBy == viewer.user.id)).someOrFail(gone)

  private def mine(user: Session.OfUser, id: UUID): Task[Onboarding] =
    saved.find(id).map(_.filter(_.addedBy == user.id)).someOrFail(gone)

  private def gone = NotFoundException("This repository isn't among yours, or its changes were applied meanwhile")

object OnboardingServiceLive:

  val layer: URLayer[AngbandClient & OnboardingPort, OnboardingService] = ZLayer.derive[OnboardingServiceLive]

  /**
   * angband-api's own limits (`api/openapi.yaml`): told when saving, not only
   * once it goes up.
   */
  // As angband-api: a name that starts with a dot is none (`..` would be a path).
  private val repositoryPattern = "[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9_-][A-Za-z0-9._-]*".r
  private val maxRepository     = 126
  private val maxTriggers       = 16
  private val maxLabel          = 50
  private val maxArguments      = 64
  private val maxArgument       = 4096

  /**
   * Who looks. `everyone`, for an admin, is each user's handle.
   */
  private final case class Viewer(user: Session.OfUser, everyone: Option[Map[UUID, String]]):
    def admin: Boolean = everyone.isDefined

    /**
     * As angband-api says it: the id, once they aren't a user.
     */
    def handle(person: UUID): String =
      if person == user.id then user.github else everyone.flatMap(_.get(person)).getOrElse(person.toString)

    /**
     * The other way round.
     */
    def idOf(handle: String): Option[UUID] =
      if handle == user.github then Some(user.id)
      else
        everyone
          .flatMap(_.collectFirst { case (id, `handle`) => id })
          .orElse(Try(UUID.fromString(handle)).toOption)

    def declared(d: DeclaredRepository): Boolean = d.declaredBy.contains(user.github)

    /**
     * Who saved the row is who declared it.
     */
    def owns(row: Onboarding, d: DeclaredRepository): Boolean = d.declaredBy.contains(handle(row.addedBy))

    def view(row: Onboarding, up: Option[DeclaredRepository]): Repository =
      Repository(
        up.fold(row.repository)(_.repository),
        row.addedBy == user.id,
        Some(
          Saved(
            row.id,
            row.settings.transformInto[Settings],
            handle(row.addedBy),
            row.startedFrom.map(_.transformInto[Settings])
          )
        ),
        up.map(upOf)
      )

  extension (d: DeclaredRepository)
    private def isFor(row: Onboarding): Boolean = d.repository.equalsIgnoreCase(row.repository)

  private def upOf(d: DeclaredRepository): Declared =
    val triggers = d.triggers.map(t => Trigger(t.label, t.command, t.profile, t.runAs.getOrElse(RunAs.labeller)))
    Declared(Settings(d.profile, triggers), d.declaredBy, d.state, d.detail, d.running)

  private def same(row: Onboarding, d: DeclaredRepository): Boolean =
    row.settings.transformInto[Settings].sameAs(upOf(d).settings)

  private def whose(d: DeclaredRepository): String =
    d.declaredBy.fold("it comes from Angband's configuration")(by => s"$by declared it")

  private def triggersOf(row: Onboarding): IO[InvalidException, List[NewTrigger]] =
    ZIO.foreach(row.settings.triggers)(t =>
      ZIO
        .fromEither(TriggerRunAs.of(t.runAs))
        .mapBoth(why => InvalidException(s"${t.label}: $why"), NewTrigger(t.label, t.command, t.profile, _))
    )

  def ownerAndName(repository: String): (String, String) =
    val (owner, name) = repository.span(_ != '/')
    (owner, name.drop(1))

  def repositoryName(written: String): IO[InvalidException, String] =
    val name = written.trim
    if repositoryPattern.matches(name) && name.length <= maxRepository then ZIO.succeed(name)
    else ZIO.fail(InvalidException("A repository is an organization and a name, as on GitHub: owner/name"))

  private def tidy(settings: Settings): IO[InvalidException, SavedSettings] =
    val blankToNone = (text: Option[String]) => text.map(_.trim).filter(_.nonEmpty)
    val tidied      = Settings(
      blankToNone(settings.profile),
      settings.triggers.map(t => t.copy(label = t.label.trim, profile = blankToNone(t.profile)))
    )
    problemOf(tidied).fold(ZIO.succeed(tidied.transformInto[SavedSettings]))(why => ZIO.fail(InvalidException(why)))

  private def problemOf(settings: Settings): Option[String] =
    val labels = settings.triggers.map(_.label)
    if settings.triggers.sizeIs > maxTriggers then Some(s"At most $maxTriggers triggers")
    else
      labels
        .diff(labels.distinct)
        .headOption
        .map(label => s"Two triggers have the label $label")
        .orElse(settings.triggers.flatMap(problemOf(_, settings.profile)).headOption)

  private def problemOf(trigger: Trigger, default: Option[String]): Option[String] =
    import trigger.*
    if label.isEmpty then Some("A trigger needs a label")
    else if label.length > maxLabel || label.contains(',') then
      Some(s"$label: a label has at most $maxLabel characters, and no comma")
    else if command.isEmpty then Some(s"$label: a command is required")
    else if command.sizeIs > maxArguments || command.exists(_.length > maxArgument) then
      Some(s"$label: at most $maxArguments arguments, of $maxArgument characters each")
    else if profile.orElse(default).isEmpty then Some(s"$label: a profile is required, here or for the repository")
    else if !RunAs.all.contains(runAs) then Some(s"$label: it runs as ${RunAs.all.mkString(", ")}")
    else None
