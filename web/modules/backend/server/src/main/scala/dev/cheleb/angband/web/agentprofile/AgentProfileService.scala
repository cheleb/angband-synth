package dev.cheleb.angband.web.agentprofile

import dev.cheleb.angband.web.angbandapi.*
import dev.cheleb.angband.web.domain.agentprofile.{SavedProfile, SavedProfilePort, Settings as SavedSettings}
import dev.cheleb.angband.web.domain.errors.*
import dev.cheleb.angband.web.domain.session.Session
import dev.cheleb.angband.web.session.{Accounts, Admins, Failures}
import io.scalaland.chimney.dsl.*
import zio.*

import java.util.UUID
import scala.util.Try

/**
 * Profiles: saved here first, then applied in the cluster or removed from it
 * (plans/phase-8-api-and-web.md, step 12c). Admins only, every call: what is in
 * the cluster is angband-api's, and it checks them again.
 *
 * A row is what waits, and goes once it's applied (plans/drafts-only.md), with
 * the same precautions as `OnboardingService`.
 */
trait AgentProfileService:
  def list(session: Session): Task[List[AgentProfile]]
  def boundary(session: Session): Task[Boundary]
  def save(session: Session, profile: NewAgentProfile): Task[Unit]
  def change(session: Session, name: String, settings: ProfileSettings): Task[Unit]

  /**
   * `seen`: what they were shown to be applied, and mean to replace.
   */
  def applyIt(session: Session, name: String, seen: Option[ProfileSettings]): Task[Unit]
  def remove(session: Session, name: String): Task[Unit]
  def forget(session: Session, name: String): Task[Unit]

final class AgentProfileServiceLive private (angband: AngbandClient, saved: SavedProfilePort)
    extends AgentProfileService:

  import AgentProfileServiceLive.*

  override def list(session: Session): Task[List[AgentProfile]] =
    for
      admin <- admin(session)
      // In this order. Remove's row outlives the object: read after it, that row would look like what is applied still.
      all     <- saved.list
      applied <- inCluster(admin.user)
      done     = all.filter(row => applied.exists(p => p.name == row.name && p.declaredBy.isDefined && same(row, p)))
      _       <- ZIO.foreachDiscard(done)(drop)
    yield
      val rows  = all.filterNot(done.contains)
      val names = (rows.map(_.name) ++ applied.map(_.name)).distinct.sorted
      names.map(name =>
        AgentProfile(
          name,
          rows
            .find(_.name == name)
            .map(row =>
              Saved(
                row.settings.transformInto[ProfileSettings],
                admin.handle(row.savedBy),
                row.changedAt,
                row.startedFrom.map(_.transformInto[ProfileSettings])
              )
            ),
          applied.find(_.name == name).map(appliedOf)
        )
      )

  override def boundary(session: Session): Task[Boundary] =
    admin(session).flatMap(a => angband.providers(a.user.token.value).mapBoth(Failures.toBrowser, boundaryOf))

  override def save(session: Session, profile: NewAgentProfile): Task[Unit] =
    for
      admin    <- admin(session)
      name     <- nameOf(profile.name)
      settings <- tidy(profile.settings)
      // A configuration profile's name may be saved: what an admin applies once the configuration lets it go.
      // What an old profile began from may be one we wouldn't save: it isn't kept, and applying then asks first.
      from  <- ZIO.foreach(profile.startedFrom)(tidy).orElseSucceed(None)
      now   <- Clock.currentDateTime
      added <- saved.add(SavedProfile(name, settings, admin.user.id, now, now, from))
      _     <- ZIO.unless(added)(ZIO.fail(ConflictException(s"A profile $name, or changes to it, waits already")))
      _     <- ZIO.logInfo(s"profile $name: saved by ${admin.user.id}")
    yield ()

  override def change(session: Session, name: String, settings: ProfileSettings): Task[Unit] =
    for
      admin   <- admin(session)
      wanted  <- tidy(settings)
      now     <- Clock.currentDateTime
      changed <- saved.change(name, wanted, admin.user.id, now)
      _       <- ZIO.unless(changed)(ZIO.fail(gone(name)))
      _       <- ZIO.logInfo(s"profile $name: changed by ${admin.user.id}")
    yield ()

  override def applyIt(session: Session, name: String, seen: Option[ProfileSettings]): Task[Unit] =
    for
      admin <- admin(session)
      row   <- saved.find(name).someOrFail(gone(name))
      s      = row.settings
      known  = row.startedFrom.map(_.transformInto[ProfileSettings]) ++ seen
      now   <- inCluster(admin.user).map(_.find(_.name == name))
      // The configuration's is angband-api's to refuse, in its words.
      _ <- ZIO.foreachDiscard(now.filter(_.declaredBy.isDefined))(p =>
             ZIO.unless(known.exists(_.sameAs(appliedOf(p).settings)) || same(row, p))(
               ZIO.fail(
                 ConflictException(s"What is applied for $name changed since you began: look at both, then apply")
               )
             )
           )
      _ <- angband
             .declareProfile(
               admin.user.token.value,
               name,
               ProfileDeclaration(
                 s.image,
                 Some(s.secrets),
                 Option.when(s.repositoryScoped.nonEmpty)(s.repositoryScoped),
                 s.hosts,
                 Option.when(s.env.nonEmpty)(s.env.map(e => ProfileEnv(e.name, e.placeholder))),
                 s.workspaceSize,
                 Some(s.triggers),
                 s.harness
               )
             )
             .mapError(Failures.toBrowser)
      _ <- ZIO.logInfo(s"profile $name: applied by ${admin.user.id}")
      _ <- applied(row)
    yield ()

  /**
   * It's in the cluster: the row has nothing more to say, unless someone
   * changed it meanwhile. Those changes then begin from what was just applied.
   */
  private def applied(row: SavedProfile): UIO[Unit] =
    saved
      .forgetUnchanged(row.name, row.changedAt)
      .flatMap(gone => ZIO.unless(gone)(saved.startFrom(row.name, row.settings)))
      .unit
      .catchAll(why => ZIO.logWarning(s"profile ${row.name}: applied, and its row stays: ${why.getMessage}"))

  /**
   * A row that says what is applied already: from before rows went, or a change
   * stopped half way. Not if it was changed since it was read.
   */
  private def drop(row: SavedProfile): UIO[Unit] =
    saved
      .forgetUnchanged(row.name, row.changedAt)
      .unit
      .catchAll(why => ZIO.logWarning(s"profile ${row.name}: its row stays: ${why.getMessage}"))

  /**
   * Its settings are saved as its declarer's, whoever removes it; changes that
   * waited are kept instead. Out of the cluster already is as good: another
   * tab.
   */
  override def remove(session: Session, name: String): Task[Unit] =
    for
      admin <- admin(session)
      row   <- saved.find(name)
      found <- inCluster(admin.user).map(_.find(_.name == name))
      // The configuration's has no declarer, and angband-api refuses to remove it.
      live = found.flatMap(p => p.declaredBy.map(by => (appliedOf(p), admin.idOf(by))))
      _   <- ZIO.when(row.isEmpty && live.exists((a, _) => !a.exact))(
             ZIO.fail(
               ConflictException(s"angband-api is too old to say what $name leaves to the cluster: upgrade it first")
             )
           )
      keep = ZIO.foreachDiscard(live)((a, by) =>
               Clock.currentDateTime.flatMap(now =>
                 saved.keep(
                   SavedProfile(name, a.settings.transformInto[SavedSettings], by.getOrElse(admin.user.id), now, now)
                 )
               )
             )
      _ <- keep
      _ <- angband
             .removeProfile(admin.user.token.value, name)
             .catchSome { case ApiFailure.Refused(problem) if problem.status == 404 => ZIO.unit }
             .mapError(Failures.toBrowser)
      // Again: a list read meanwhile took the row for one already applied, and may have dropped it, or be about to.
      _ <- keep
      _ <- ZIO.logInfo(s"profile $name: removed by ${admin.user.id}")
    yield ()

  override def forget(session: Session, name: String): Task[Unit] =
    for
      admin <- admin(session)
      _     <- saved.find(name).someOrFail(gone(name))
      _     <- saved.forget(name)
      _     <- ZIO.logInfo(s"profile $name: forgotten by ${admin.user.id}")
    yield ()

  private def inCluster(user: Session.OfUser): Task[List[Profile]] =
    angband.profiles(user.token.value).mapBoth(Failures.toBrowser, _.profiles)

  /**
   * Only an admin may see the users' list: that's how angband-api says who is
   * one. It decides again at every write.
   */
  private def admin(session: Session): Task[Admin] =
    for
      user     <- Accounts.user(session)
      everyone <- Admins.users(angband, user).someOrFail(ForbiddenException("The profiles are the admins'"))
    yield Admin(user, everyone.map(u => u.id -> u.github).toMap)

object AgentProfileServiceLive:

  val layer: URLayer[AngbandClient & SavedProfilePort, AgentProfileService] = ZLayer.derive[AgentProfileServiceLive]

  /**
   * angband-api's limits (`api/openapi.yaml`): told when saving, not only once
   * it's applied.
   */
  private val namePattern        = "[a-z0-9]([-a-z0-9]*[a-z0-9])?".r
  private val secretPattern      = "[A-Z][A-Z0-9_]*".r
  private val variablePattern    = "[A-Za-z_][A-Za-z0-9_]*".r
  private val placeholderPattern = "ANGBAND_PH_[A-Za-z0-9_]*".r
  private val maxName            = 63
  private val maxSecrets         = 32
  private val maxHosts           = 64
  private val maxEnv             = 64

  private final case class Admin(user: Session.OfUser, everyone: Map[UUID, String]):
    /**
     * As angband-api says it: the id, once they aren't a user.
     */
    def handle(person: UUID): String =
      if person == user.id then user.github else everyone.getOrElse(person, person.toString)

    /**
     * The other way round.
     */
    def idOf(handle: String): Option[UUID] =
      if handle == user.github then Some(user.id)
      else everyone.collectFirst { case (id, `handle`) => id }.orElse(Try(UUID.fromString(handle)).toOption)

  private def same(row: SavedProfile, p: Profile): Boolean =
    val a = appliedOf(p)
    a.exact && row.settings.transformInto[ProfileSettings].sameAs(a.settings)

  private[agentprofile] def appliedOf(p: Profile): Applied =
    val defaults = p.clusterDefaults.getOrElse(Nil)
    Applied(
      ProfileSettings(
        Option.unless(defaults.contains("image"))(p.image),
        p.secrets,
        p.repositoryScoped.getOrElse(Nil),
        p.hosts,
        p.env.getOrElse(Nil).map(e => EnvVar(e.name, e.placeholder)),
        Option.unless(defaults.contains("workspaceSize"))(p.workspaceSize),
        p.triggers.getOrElse(false),
        p.harness.filterNot(_ => defaults.contains("harness"))
      ),
      p.declaredBy,
      p.image,
      p.workspaceSize,
      exact = p.clusterDefaults.isDefined,
      harness = p.harness
    )

  private def boundaryOf(p: Providers): Boundary =
    Boundary(
      p.hosts,
      p.secrets,
      p.harnesses.map(
        _.map(h => dev.cheleb.angband.web.agentprofile.Harness(h.name, h.default.contains(true), h.credentials))
      )
    )

  private def gone(name: String) = NotFoundException(
    s"Nothing waits for profile $name: it was applied or forgotten meanwhile"
  )

  def nameOf(written: String): IO[InvalidException, String] =
    val name = written.trim
    if namePattern.matches(name) && name.length <= maxName then ZIO.succeed(name)
    else ZIO.fail(InvalidException("A profile's name: lower-case letters, digits and dashes, 63 at most"))

  private def tidy(settings: ProfileSettings): IO[InvalidException, SavedSettings] =
    val words  = (l: List[String]) => l.map(_.trim).filter(_.nonEmpty).distinct
    val tidied = settings.copy(
      image = settings.image.map(_.trim).filter(_.nonEmpty),
      secrets = words(settings.secrets),
      repositoryScoped = words(settings.repositoryScoped),
      hosts = words(settings.hosts),
      env = settings.env.map(e => EnvVar(e.name.trim, e.placeholder.trim)).filter(_.name.nonEmpty),
      workspaceSize = settings.workspaceSize.map(_.trim).filter(_.nonEmpty),
      harness = settings.harness.map(_.trim).filter(_.nonEmpty)
    )
    problemOf(tidied).fold(ZIO.succeed(tidied.transformInto[SavedSettings]))(why => ZIO.fail(InvalidException(why)))

  private def problemOf(s: ProfileSettings): Option[String] =
    val names = s.env.map(_.name)
    if s.hosts.isEmpty then Some("A profile needs a host")
    else if s.hosts.sizeIs > maxHosts || s.secrets.sizeIs > maxSecrets || s.env.sizeIs > maxEnv then
      Some(s"At most $maxHosts hosts, $maxSecrets secrets and $maxEnv variables")
    else if s.harness.exists(h => !namePattern.matches(h) || h.length > maxName) then
      Some("A harness's name: lower-case letters, digits and dashes, 63 at most")
    else
      s.secrets
        .find(!secretPattern.matches(_))
        .map(x => s"$x: a secret's name is upper case, digits and _")
        .orElse(
          s.repositoryScoped
            .find(!s.secrets.contains(_))
            .map(x => s"$x is narrowed to the repository, and isn't one of its secrets")
        )
        .orElse(names.diff(names.distinct).headOption.map(n => s"The variable $n is there twice"))
        .orElse(s.env.find(e => !variablePattern.matches(e.name)).map(e => s"${e.name}: a variable's name"))
        .orElse(
          s.env
            .find(e => !placeholderPattern.matches(e.placeholder))
            .map(e => s"${e.name}: a placeholder (ANGBAND_PH_…), never a value")
        )
