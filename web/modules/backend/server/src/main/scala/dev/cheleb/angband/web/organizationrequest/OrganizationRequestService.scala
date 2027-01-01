package dev.cheleb.angband.web.organizationrequest

import dev.cheleb.angband.web.admin.OrganizationController
import dev.cheleb.angband.web.angbandapi.*
import dev.cheleb.angband.web.domain.errors.*
import dev.cheleb.angband.web.domain.organizationrequest.*
import dev.cheleb.angband.web.domain.session.*
import dev.cheleb.angband.web.registration.Refusal
import dev.cheleb.angband.web.session.*
import zio.*

import java.util.UUID

/**
 * Asking to onboard a GitHub organization one owns, and an admin's answer
 * (plans/organization-requests.md). GitHub says who owns it, through
 * angband-api; angband-api says who is an admin, and keeps the approval.
 */
trait OrganizationRequestService:
  /**
   * Where to send the browser: GitHub asks them to let Angband read their
   * organizations, for this question only.
   */
  def start(session: Session, wanted: NewOrganizationRequest): Task[Started]

  /**
   * GitHub sent the browser back. None: the request is made.
   */
  def finish(asking: AskingOrganization, codeVerifier: String, answer: GitHubAnswer): UIO[Option[AskFailure]]

  def mine(session: Session): Task[MyOnboardings]
  def forget(session: Session, id: UUID): Task[Unit]
  def waiting(session: Session): Task[List[WaitingOrganization]]
  def accept(session: Session, id: UUID): Task[Unit]
  def acceptAgain(session: Session, owner: String, user: UUID): Task[Unit]
  def refuse(session: Session, id: UUID, refusal: Refusal): Task[Unit]

final class OrganizationRequestServiceLive private (
  angband: AngbandClient,
  requests: OrganizationRequestPort,
  logins: SessionStore[LoginInProgress]
) extends OrganizationRequestService:

  override def start(session: Session, wanted: NewOrganizationRequest): Task[Started] =
    val owner = wanted.owner.trim
    for
      who     <- Accounts.user(session)
      _       <- OrganizationController.login(owner)
      message <- Messages.tidy(wanted.message)
      waits   <- requests.waitingFor(owner)
      _       <- ZIO.foreachDiscard(waits)(r =>
             ZIO.fail(
               ConflictException(
                 if r.askedBy == who.id then s"You asked for ${r.owner} already: an admin has to answer"
                 else s"Someone else asked for ${r.owner} already: an admin has to answer"
               )
             )
           )
      key      <- Secrets.make
      state    <- Secrets.make
      verifier <- Secrets.make
      page     <- angband
                .startOwnershipCheck(who.token.value, owner, WebLoginRequest(state, Secrets.challenge(verifier)))
                .mapError(Failures.toBrowser)
      asking = AskingOrganization(who, owner, message)
      _     <- logins.put(key, LoginInProgress(state, verifier, None, Some(asking)), SessionServiceLive.loginLasts)
    yield Started(key, page.authorizationUrl)

  override def finish(
    asking: AskingOrganization,
    codeVerifier: String,
    answer: GitHubAnswer
  ): UIO[Option[AskFailure]] =
    ((answer.error, answer.code) match
      case (Some("access_denied"), _) => ZIO.some(AskFailure.Declined)
      case (None, Some(code))         => check(asking, WebTokenRequest(code, codeVerifier))
      case (error, _)                 =>
        ZIO.logWarning(s"organization ${asking.owner}: GitHub answered ${error.getOrElse("no code")}") *>
          ZIO.some(AskFailure.Unavailable)
    ).catchAllCause(cause => ZIO.logErrorCause(s"asking for ${asking.owner}", cause).as(Some(AskFailure.Unavailable)))

  private def check(asking: AskingOrganization, code: WebTokenRequest): Task[Option[AskFailure]] =
    angband.finishOwnershipCheck(asking.who.token.value, asking.owner, code).either.flatMap {
      // Any other word is a role we don't know: no request on it.
      case Right(o) if o.role == "owner" || o.role == "unknown" => keep(asking, o.owner, verified = o.role == "owner")
      case Right(_)                                             => ZIO.some(AskFailure.NotOwner)
      case Left(ApiFailure.Refused(problem))                    =>
        (problem.code, problem.status) match
          case ("login_expired", _) | (_, 401) => ZIO.some(AskFailure.Expired)
          case ("forbidden", _)                => ZIO.some(AskFailure.WrongAccount)
          case ("conflict", _)                 => ZIO.some(AskFailure.Taken)
          case _                               => ZIO.fail(ApiFailure.Refused(problem))
      case Left(failure) => ZIO.fail(failure)
    }

  private def keep(asking: AskingOrganization, owner: String, verified: Boolean): Task[Option[AskFailure]] =
    import asking.who
    for
      id   <- Random.nextUUID
      now  <- Clock.currentDateTime
      made <- requests.ask(OrganizationRequest(id, owner, who.id, who.github, asking.message, verified, now))
      _    <- ZIO.when(made)(
             ZIO.logInfo(
               s"organization $owner: asked for by ${who.id}, ${if verified then "its owner" else "not verified"}"
             )
           )
    yield Option.unless(made)(AskFailure.Taken)

  override def mine(session: Session): Task[MyOnboardings] =
    for
      who      <- Accounts.user(session)
      accepted <- angband.onboardings(who.token.value).mapError(Failures.toBrowser)
      asked    <- requests.of(who.id)
    yield MyOnboardings(
      asked.map(r => MyOrganizationRequest(r.id, r.owner, r.requestedAt, !r.waits, r.reason)),
      accepted.map(OrganizationController.view)
    )

  override def forget(session: Session, id: UUID): Task[Unit] =
    for
      who  <- Accounts.user(session)
      _    <- angband.me(who.token.value).mapError(Failures.toBrowser) // still a user
      done <- requests.forget(id, who.id)
      _    <- ZIO.unless(done)(ZIO.fail(NotFoundException("No such request of yours")))
    yield ()

  override def waiting(session: Session): Task[List[WaitingOrganization]] =
    asAdmin(session) *> requests.waiting.map(
      _.map(r => WaitingOrganization(r.id, r.owner, r.github, r.message, r.verified, r.requestedAt))
    )

  /**
   * The approval first, as the admin. If forgetting the request fails, it still
   * waits here, and accepting it again finishes: angband-api takes the same
   * person twice.
   */
  override def accept(session: Session, id: UUID): Task[Unit] =
    for
      admin   <- Accounts.user(session)
      _       <- asAdmin(session)
      request <- find(id)
      _       <- approve(admin, request.owner, request.askedBy)
      done    <- requests.accepted(id)
      _       <- ZIO.unless(done)(
             ZIO.fail(
               ConflictException(
                 s"${request.owner} is accepted, but its request was refused or taken back meanwhile: " +
                   "remove the organization if that was meant"
               )
             )
           )
    yield ()

  override def acceptAgain(session: Session, owner: String, user: UUID): Task[Unit] =
    for
      admin <- Accounts.user(session)
      _     <- OrganizationController.login(owner)
      _     <- approve(admin, owner, user)
    yield ()

  private def approve(admin: Session.OfUser, owner: String, user: UUID): Task[Unit] =
    angband.approveOrganization(admin.token.value, owner, user).mapError(Failures.toBrowser) *>
      ZIO.logInfo(s"organization $owner: $user accepted to onboard it, by ${admin.id}")

  override def refuse(session: Session, id: UUID, refusal: Refusal): Task[Unit] =
    for
      admin   <- asAdmin(session)
      reason  <- Messages.tidy(refusal.reason)
      request <- find(id)
      now     <- Clock.currentDateTime
      done    <- requests.refuse(id, now, admin.id, reason)
      _       <- ZIO.unless(done)(ZIO.fail(answered))
      _       <- ZIO.logInfo(s"organization ${request.owner}: ${request.askedBy} refused, by ${admin.id}")
    yield ()

  private def find(id: UUID): Task[OrganizationRequest] =
    requests.find(id).flatMap {
      case Some(r) if r.waits => ZIO.succeed(r)
      case Some(_)            => ZIO.fail(answered)
      case None               => ZIO.fail(NotFoundException("This request is gone: answered, or taken back"))
    }

  private def answered = ConflictException("Another admin has answered already")

  /**
   * Only an admin gets the users' list: Kubernetes says who is one.
   */
  private def asAdmin(session: Session): Task[Session.OfUser] =
    for
      admin <- Accounts.user(session)
      _     <- angband.users(admin.token.value).mapError(Failures.toBrowser)
    yield admin

object OrganizationRequestServiceLive:
  val layer: URLayer[
    AngbandClient & OrganizationRequestPort & SessionStore[LoginInProgress],
    OrganizationRequestService
  ] = ZLayer.derive[OrganizationRequestServiceLive]
