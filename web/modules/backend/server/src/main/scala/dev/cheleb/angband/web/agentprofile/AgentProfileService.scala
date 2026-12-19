package dev.cheleb.angband.web.agentprofile

import dev.cheleb.angband.web.angbandapi.*
import dev.cheleb.angband.web.domain.agentprofile.{SavedProfile, SavedProfilePort, Settings as SavedSettings}
import dev.cheleb.angband.web.domain.errors.*
import dev.cheleb.angband.web.domain.session.Session
import dev.cheleb.angband.web.session.{Accounts, Admins, Failures}
import io.scalaland.chimney.dsl.*
import zio.*

import java.util.UUID

/**
 * Profiles: saved here first, then applied in the cluster or removed from it
 * (plans/phase-8-api-and-web.md, step 12c). Admins only, every call: what is in
 * the cluster is angband-api's, and it checks them again.
 */
trait AgentProfileService:
  def list(session: Session): Task[List[AgentProfile]]
  def boundary(session: Session): Task[Boundary]
  def save(session: Session, profile: NewAgentProfile): Task[Unit]
  def change(session: Session, name: String, settings: ProfileSettings): Task[Unit]
  def applyIt(session: Session, name: String): Task[Unit]
  def remove(session: Session, name: String): Task[Unit]
  def forget(session: Session, name: String): Task[Unit]

final class AgentProfileServiceLive private (angband: AngbandClient, saved: SavedProfilePort)
    extends AgentProfileService:

  import AgentProfileServiceLive.*

  override def list(session: Session): Task[List[AgentProfile]] =
    for
      admin   <- admin(session)
      applied <- inCluster(admin.user)
      rows    <- saved.list
    yield
      val names = (rows.map(_.name) ++ applied.map(_.name)).distinct.sorted
      names.map(name =>
        AgentProfile(
          name,
          rows
            .find(_.name == name)
            .map(row => Saved(row.settings.transformInto[ProfileSettings], admin.handle(row.savedBy), row.changedAt)),
          applied.find(_.name == name).map(appliedOf)
        )
      )

  override def boundary(session: Session): Task[Boundary] =
    admin(session).flatMap(a =>
      angband.providers(a.user.token.value).mapBoth(Failures.toBrowser, p => Boundary(p.hosts, p.secrets))
    )

  override def save(session: Session, profile: NewAgentProfile): Task[Unit] =
    for
      admin    <- admin(session)
      name     <- nameOf(profile.name)
      settings <- tidy(profile.settings)
      applied  <- inCluster(admin.user)
      _        <- ZIO.when(applied.exists(p => p.name == name && p.declaredBy.isEmpty))(
             ZIO.fail(ConflictException(s"$name is Angband's configuration's: change it there"))
           )
      now   <- Clock.currentDateTime
      added <- saved.add(SavedProfile(name, settings, admin.user.id, now, now))
      _     <- ZIO.unless(added)(ZIO.fail(ConflictException(s"A profile $name is saved already")))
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

  override def applyIt(session: Session, name: String): Task[Unit] =
    for
      admin <- admin(session)
      row   <- saved.find(name).someOrFail(gone(name))
      s      = row.settings
      _     <- angband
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
                 Some(s.triggers)
               )
             )
             .mapError(Failures.toBrowser)
      _ <- ZIO.logInfo(s"profile $name: applied by ${admin.user.id}")
    yield ()

  /**
   * Out of the cluster already is as good: another tab.
   */
  override def remove(session: Session, name: String): Task[Unit] =
    for
      admin <- admin(session)
      _     <- angband
             .removeProfile(admin.user.token.value, name)
             .catchSome { case ApiFailure.Refused(problem) if problem.status == 404 => ZIO.unit }
             .mapError(Failures.toBrowser)
      _ <- ZIO.logInfo(s"profile $name: removed by ${admin.user.id}")
    yield ()

  override def forget(session: Session, name: String): Task[Unit] =
    for
      admin   <- admin(session)
      _       <- saved.find(name).someOrFail(gone(name))
      applied <- inCluster(admin.user)
      _       <- ZIO.when(applied.exists(p => p.name == name && p.declaredBy.isDefined))(
             ZIO.fail(ConflictException(s"$name is in the cluster: remove it first"))
           )
      _ <- saved.forget(name)
      _ <- ZIO.logInfo(s"profile $name: forgotten by ${admin.user.id}")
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

  private def appliedOf(p: Profile): Applied =
    Applied(
      ProfileSettings(
        Some(p.image),
        p.secrets,
        p.repositoryScoped.getOrElse(Nil),
        p.hosts,
        p.env.getOrElse(Nil).map(e => EnvVar(e.name, e.placeholder)),
        Some(p.workspaceSize),
        p.triggers.getOrElse(false)
      ),
      p.declaredBy
    )

  private def gone(name: String) = NotFoundException(s"No profile $name is saved")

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
      workspaceSize = settings.workspaceSize.map(_.trim).filter(_.nonEmpty)
    )
    problemOf(tidied).fold(ZIO.succeed(tidied.transformInto[SavedSettings]))(why => ZIO.fail(InvalidException(why)))

  private def problemOf(s: ProfileSettings): Option[String] =
    val names = s.env.map(_.name)
    if s.hosts.isEmpty then Some("A profile needs a host")
    else if s.hosts.sizeIs > maxHosts || s.secrets.sizeIs > maxSecrets || s.env.sizeIs > maxEnv then
      Some(s"At most $maxHosts hosts, $maxSecrets secrets and $maxEnv variables")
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
