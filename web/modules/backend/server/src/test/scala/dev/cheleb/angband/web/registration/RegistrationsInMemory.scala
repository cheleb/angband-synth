package dev.cheleb.angband.web.registration

import dev.cheleb.angband.web.domain.registration.*
import zio.*
import zio.test.*

/**
 * For the other tests. It follows the same contract as PostgreSQL's.
 */
final class RegistrationsInMemory private (rows: Ref[Map[Long, Registration]]) extends RegistrationPort:

  override def ask(registration: Registration): UIO[Unit] =
    rows.update(_.updatedWith(registration.githubId) {
      case None                                            => Some(registration)
      case Some(r) if r.state == RegistrationState.Waiting =>
        Some(r.copy(github = registration.github, message = registration.message.orElse(r.message)))
      case decided => decided
    })

  override def find(githubId: Long): UIO[Option[Registration]] = rows.get.map(_.get(githubId))

  override def waiting: UIO[List[Registration]] =
    rows.get.map(_.values.filter(_.state == RegistrationState.Waiting).toList.sortBy(_.requestedAt.toInstant))

  override def decide(githubId: Long, decision: Decision): UIO[Boolean] =
    rows.modify(all =>
      all.get(githubId) match
        case Some(r) if r.state == RegistrationState.Waiting =>
          val decided = r.copy(
            state = decision.state,
            decidedAt = Some(decision.at),
            decidedBy = Some(decision.by),
            reason = decision.reason
          )
          (true, all.updated(githubId, decided))
        case _ => (false, all)
    )

  override def notAUser(githubId: Long, github: String): UIO[Unit] =
    rows.update(
      _.updatedWith(githubId)(_.filterNot(_.state == RegistrationState.Approved).map(_.copy(github = github)))
    )

object RegistrationsInMemory:
  val layer: ULayer[RegistrationPort] =
    ZLayer(Ref.make(Map.empty[Long, Registration]).map(RegistrationsInMemory(_)))

object RegistrationsInMemorySpec extends ZIOSpecDefault:
  def spec = suite("the tests' registrations")(RegistrationPortContract.tests*).provide(RegistrationsInMemory.layer) @@
    TestAspect.withLiveRandom
