package dev.cheleb.angband.web.registration

import dev.cheleb.angband.web.account.{Account, JoinRequest}
import dev.cheleb.angband.web.angbandapi.*
import dev.cheleb.angband.web.domain.errors.*
import dev.cheleb.angband.web.domain.registration.*
import dev.cheleb.angband.web.domain.session.Session
import dev.cheleb.angband.web.session.{Accounts, Failures, Messages}
import zio.*

/**
 * Asking to join, and an admin's answer (plans/phase-8-api-and-web.md, decision
 * 29). angband-api says who is an admin, at each call.
 */
trait RegistrationService:
  def ask(session: Session, request: JoinRequest): Task[Account]
  def waiting(session: Session): Task[List[WaitingPerson]]
  def approve(session: Session, githubId: Long): Task[Unit]
  def refuse(session: Session, githubId: Long, refusal: Refusal): Task[Unit]

final class RegistrationServiceLive private (angband: AngbandClient, registrations: RegistrationPort)
    extends RegistrationService:

  override def ask(session: Session, request: JoinRequest): Task[Account] =
    session match
      case _: Session.OfUser       => ZIO.fail(ConflictException("You're a user already"))
      case who: Session.OfStranger =>
        for
          message <- Messages.tidy(request.message)
          now     <- Clock.currentDateTime
          _       <- registrations.ask(Registration(who.githubId, who.github, message, RegistrationState.Waiting, now))
          now     <- registrations.find(who.githubId)
        yield Accounts.ofStranger(who, now)

  override def waiting(session: Session): Task[List[WaitingPerson]] =
    asAdmin(session) *>
      registrations.waiting.map(_.map(r => WaitingPerson(r.githubId, r.github, r.message, r.requestedAt)))

  /**
   * The user first, as the admin: angband-api checks with GitHub that the
   * number and the handle go together. If the second write fails, they are
   * still waiting here, and approving again finishes it.
   */
  override def approve(session: Session, githubId: Long): Task[Unit] =
    for
      admin  <- user(session)
      person <- find(githubId)
      _      <- angband
             .addUser(admin.token.value, UserAddition(person.github, Some(githubId)))
             .mapError(Failures.toBrowser)
      _ <- decide(admin, githubId, RegistrationState.Approved, None)
      _ <- ZIO.logInfo(s"registration of ${person.github} ($githubId): approved by ${admin.id}")
    yield ()

  override def refuse(session: Session, githubId: Long, refusal: Refusal): Task[Unit] =
    for
      (admin, users) <- asAdmin(session)
      reason         <- Messages.tidy(refusal.reason)
      person         <- find(githubId)
      // An approval that stopped half way, or `angband users add`.
      _ <- ZIO.when(users.exists(_.githubId == githubId))(
             ZIO.fail(ConflictException(s"${person.github} is a user already: suspend them instead"))
           )
      _ <- decide(admin, githubId, RegistrationState.Refused, reason)
      _ <- ZIO.logInfo(s"registration of ${person.github} ($githubId): refused by ${admin.id}")
    yield ()

  private def find(githubId: Long): Task[Registration] =
    registrations.find(githubId).flatMap {
      case Some(r) if r.state == RegistrationState.Waiting => ZIO.succeed(r)
      case Some(_)                                         => ZIO.fail(alreadyDecided)
      case None                                            => ZIO.fail(NotFoundException("Nobody is waiting under this number"))
    }

  private def decide(
    admin: Session.OfUser,
    githubId: Long,
    state: RegistrationState,
    reason: Option[String]
  ): Task[Unit] =
    Clock.currentDateTime
      .flatMap(now => registrations.decide(githubId, Decision(state, now, admin.id, reason)))
      .flatMap(done => ZIO.unless(done)(ZIO.fail(alreadyDecided)).unit)

  private def alreadyDecided = ConflictException("Another admin has answered already")

  private def user(session: Session): IO[ForbiddenException, Session.OfUser] =
    session match
      case user: Session.OfUser  => ZIO.succeed(user)
      case _: Session.OfStranger => ZIO.fail(ForbiddenException("You aren't a user"))

  /**
   * Only an admin gets the users' list: Kubernetes says who is one.
   */
  private def asAdmin(session: Session): Task[(Session.OfUser, List[User])] =
    for
      admin <- user(session)
      users <- angband.users(admin.token.value).mapError(Failures.toBrowser)
    yield (admin, users)

object RegistrationServiceLive:
  val layer: URLayer[AngbandClient & RegistrationPort, RegistrationService] = ZLayer.derive[RegistrationServiceLive]
