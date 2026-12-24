package dev.cheleb.angband.web.agentprofile

import dev.cheleb.angband.web.domain.agentprofile.*
import zio.*
import zio.test.*

import java.time.OffsetDateTime
import java.util.UUID

/**
 * For the other tests. It follows the same contract as PostgreSQL's.
 */
final class SavedProfilesInMemory private (rows: Ref[Map[String, SavedProfile]]) extends SavedProfilePort:

  override def add(profile: SavedProfile): UIO[Boolean] =
    rows.modify(all => if all.contains(profile.name) then (false, all) else (true, all.updated(profile.name, profile)))

  override def find(name: String): UIO[Option[SavedProfile]] = rows.get.map(_.get(name))

  override def list: UIO[List[SavedProfile]] = rows.get.map(_.values.toList.sortBy(_.name))

  override def change(name: String, settings: Settings, by: UUID, at: OffsetDateTime): UIO[Boolean] =
    rows.modify(all =>
      (all.contains(name), all.updatedWith(name)(_.map(_.copy(settings = settings, savedBy = by, changedAt = at))))
    )

  override def startFrom(name: String, live: Settings): UIO[Unit] =
    rows.update(_.updatedWith(name)(_.map(_.copy(startedFrom = Some(live)))))

  override def keep(profile: SavedProfile): UIO[Unit] =
    rows.update(_.updatedWith(profile.name)(there => Some(there.fold(profile)(_.copy(changedAt = profile.changedAt)))))

  override def forget(name: String): UIO[Unit] = rows.update(_ - name)

  override def forgetUnchanged(name: String, since: OffsetDateTime): UIO[Boolean] =
    rows.modify(all => if all.get(name).exists(_.changedAt == since) then (true, all - name) else (false, all))

object SavedProfilesInMemory:
  val layer: ULayer[SavedProfilePort] = ZLayer(Ref.make(Map.empty[String, SavedProfile]).map(SavedProfilesInMemory(_)))

object SavedProfilesInMemorySpec extends ZIOSpecDefault:
  def spec = suite("the tests' saved profiles")(SavedProfilePortContract.tests*).provide(SavedProfilesInMemory.layer)
