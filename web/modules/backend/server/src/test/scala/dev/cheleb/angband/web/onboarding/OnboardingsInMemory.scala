package dev.cheleb.angband.web.onboarding

import dev.cheleb.angband.web.domain.onboarding.{Onboarding, OnboardingPort, Settings as SavedSettings}
import zio.*
import zio.test.*

import java.time.OffsetDateTime
import java.util.UUID

/**
 * For the other tests. It follows the same contract as PostgreSQL's.
 */
final class OnboardingsInMemory private (rows: Ref[Map[UUID, Onboarding]]) extends OnboardingPort:

  override def add(onboarding: Onboarding): UIO[Boolean] =
    rows.modify(all =>
      if all.values.exists(o => o.addedBy == onboarding.addedBy && o.repository.equalsIgnoreCase(onboarding.repository))
      then (false, all)
      else (true, all.updated(onboarding.id, onboarding))
    )

  override def find(id: UUID): UIO[Option[Onboarding]] = rows.get.map(_.get(id))

  override def list(addedBy: Option[UUID]): UIO[List[Onboarding]] =
    rows.get.map(_.values.filter(o => addedBy.forall(_ == o.addedBy)).toList.sortBy(_.repository.toLowerCase))

  override def change(id: UUID, settings: SavedSettings, at: OffsetDateTime): UIO[Boolean] =
    rows.modify(all => (all.contains(id), all.updatedWith(id)(_.map(_.copy(settings = settings, changedAt = at)))))

  override def startFrom(id: UUID, live: SavedSettings): UIO[Unit] =
    rows.update(_.updatedWith(id)(_.map(_.copy(startedFrom = Some(live)))))

  override def keep(onboarding: Onboarding): UIO[Unit] =
    rows.update(all =>
      all.values
        .find(o => o.addedBy == onboarding.addedBy && o.repository.equalsIgnoreCase(onboarding.repository))
        .fold(all.updated(onboarding.id, onboarding))(o => all.updated(o.id, o.copy(changedAt = onboarding.changedAt)))
    )

  override def forget(id: UUID): UIO[Unit] = rows.update(_ - id)

  override def forgetUnchanged(id: UUID, since: OffsetDateTime): UIO[Boolean] =
    rows.modify(all => if all.get(id).exists(_.changedAt == since) then (true, all - id) else (false, all))

object OnboardingsInMemory:
  val layer: ULayer[OnboardingPort] = ZLayer(Ref.make(Map.empty[UUID, Onboarding]).map(OnboardingsInMemory(_)))

object OnboardingsInMemorySpec extends ZIOSpecDefault:
  def spec = suite("the tests' onboarded repositories")(OnboardingPortContract.tests*)
    .provide(OnboardingsInMemory.layer) @@ TestAspect.withLiveRandom
