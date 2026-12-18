package dev.cheleb.angband.web.agent

import dev.cheleb.angband.web.angbandapi.{AgentStart, AngbandClient, ApiFailure, ProblemCode}
import dev.cheleb.angband.web.domain.errors.*
import dev.cheleb.angband.web.domain.session.Session
import dev.cheleb.angband.web.onboarding.OnboardingServiceLive.repositoryName
import dev.cheleb.angband.web.session.{Accounts, Failures}
import zio.*
import zio.stream.{SubscriptionRef, ZStream}

import java.util.UUID

/**
 * The agents being started (plans/phase-8-api-and-web.md, step 10a).
 * angband-api stops a start when its client goes away: here, that client is
 * this server, so a start outlives the page that asked for it. It doesn't
 * outlive the server: asking again resumes it.
 */
trait StartService:
  /**
   * Answers once the start goes on. Refused at once if the name is taken.
   */
  def start(session: Session, agent: String, wanted: NewAgent): Task[Unit]

  /**
   * The user's start of that name, now and at each change.
   */
  def follow(user: UUID, agent: String): ZStream[Any, Nothing, Option[Start]]

  /**
   * The agent was stopped: so is its start, if it still goes on.
   */
  def abandon(user: UUID, agent: String): UIO[Unit]

final class StartServiceLive private (
  angband: AngbandClient,
  going: SubscriptionRef[Map[StartServiceLive.Key, StartServiceLive.Going]],
  scope: Scope
) extends StartService:

  import StartServiceLive.*

  override def start(session: Session, agent: String, wanted: NewAgent): Task[Unit] =
    for
      user       <- Accounts.user(session)
      written    <- repositoryName(wanted.repository)
      repository <- notTaken(user.token.value, agent, written)
      tidied      = wanted.copy(repository = repository, profile = wanted.profile.filter(_.nonEmpty))
      stop       <- Promise.make[Nothing, Unit]
      key         = Key(user.id, agent)
      refused    <- going.modify(all => reserve(all, key, Going(Start(tidied), stop)))
      _          <- ZIO.foreachDiscard(refused)(ZIO.fail(_))
      _          <- ZIO.logInfo(s"agent $agent: start asked by ${user.id}")
      _          <- run(user.token.value, key, stop, tidied).forkIn(scope)
    yield ()

  override def follow(user: UUID, agent: String): ZStream[Any, Nothing, Option[Start]] =
    going.changes.map(_.get(Key(user, agent)).map(_.start)).changes

  override def abandon(user: UUID, agent: String): UIO[Unit] =
    going
      .modify(all => (all.get(Key(user, agent)), all - Key(user, agent)))
      .flatMap(ZIO.foreachDiscard(_)(_.stop.succeed(())))

  /**
   * angband-api refuses it too, but only once the start goes on: too late for
   * the form they're writing in. Answers the repository as the agent has it:
   * GitHub ignores its case, angband-api doesn't.
   */
  private def notTaken(token: String, agent: String, repository: String): Task[String] =
    angband
      .agent(token, agent)
      .map(_.repository)
      .catchSome { case ApiFailure.Refused(problem) if problem.status == 404 => ZIO.succeed(repository) }
      .mapError(Failures.toBrowser)
      .filterOrElseWith(_.equalsIgnoreCase(repository))(other =>
        ZIO.fail(ConflictException(s"Your agent $agent works on $other already: give this one another name"))
      )

  private def run(token: String, key: Key, stop: Promise[Nothing, Unit], wanted: NewAgent): UIO[Unit] =
    val asked = AgentStart(wanted.repository, wanted.profile, Some(wanted.ttlSeconds), Some(wanted.credentials))
    val steps = angband
      .startAgent(token, key.agent, asked)
      .runForeach(step => change(key, stop)(s => s.copy(steps = (s.steps :+ step).takeRight(keptSteps))))
      .as(StartEnd())
      .catchAll(failure =>
        ZIO.logWarning(s"agent ${key.agent}: start: ${failure.getMessage}").as(StartEnd(Some(problemOf(failure, key))))
      )
      .timeoutTo(StartEnd(Some(s"Still not up after ${longest.toMinutes} minutes. Asking again resumes the start.")))(
        identity
      )(longest)
      .catchAllCause(cause =>
        ZIO.logErrorCause(s"agent ${key.agent}: start", cause).as(StartEnd(Some("The start failed. Try again.")))
      )
      .flatMap(end => change(key, stop)(_.copy(end = Some(end))))
    (steps *> ZIO.sleep(kept)).raceFirst(stop.await) *> going.update(all =>
      if all.get(key).exists(_.stop eq stop) then all - key else all
    )

  /**
   * Nothing, if this start was abandoned, or another took its place.
   */
  private def change(key: Key, stop: Promise[Nothing, Unit])(f: Start => Start): UIO[Unit] =
    going.update(all =>
      all.get(key).filter(_.stop eq stop).fold(all)(g => all.updated(key, g.copy(start = f(g.start))))
    )

object StartServiceLive:

  private[agent] final case class Key(user: UUID, agent: String)

  /**
   * `stop` is also what tells this start from the next of the same name.
   */
  private[agent] final case class Going(start: Start, stop: Promise[Nothing, Unit])

  /**
   * What ended stays this long, for a page opened again.
   */
  private val kept      = 10.minutes
  private val keptSteps = 100

  /**
   * angband-api has shorter limits for each step but the clone.
   */
  private val longest = 30.minutes
  private val atOnce  = 10

  private def reserve(
    all: Map[Key, Going],
    key: Key,
    next: Going
  ): (Option[ConflictException], Map[Key, Going]) =
    val unfinished = all.filter((k, g) => k.user == key.user && g.start.end.isEmpty)
    if unfinished.contains(key) then (Some(ConflictException(s"${key.agent} is starting already")), all)
    else if unfinished.sizeIs >= atOnce then
      (Some(ConflictException(s"You have $atOnce agents starting: wait for one to be up")), all)
    else (None, all.updated(key, next))

  private def problemOf(failure: ApiFailure, key: Key): String =
    failure match
      case ApiFailure.NoAnswer(_)                                               => "Angband lost sight of this start. Asking again resumes it."
      case ApiFailure.Refused(problem) if problem.code == ProblemCode.nameTaken =>
        s"You have an agent ${key.agent} already, for another repository: give this one another name"
      case ApiFailure.Refused(problem) => problem.detail.getOrElse(problem.title)

  val layer: URLayer[AngbandClient, StartService] =
    ZLayer.scoped {
      for
        angband <- ZIO.service[AngbandClient]
        going   <- SubscriptionRef.make(Map.empty[Key, Going])
        scope   <- ZIO.scope
      yield StartServiceLive(angband, going, scope)
    }
