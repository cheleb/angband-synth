package dev.cheleb.angband.web.backend.magnum

import com.augustnagro.magnum.*
import com.augustnagro.magnum.ziomagnum.*
import dev.cheleb.angband.web.domain.onboarding.*
import io.scalaland.chimney.dsl.*
import zio.*
import zio.json.*

import java.time.OffsetDateTime
import java.util.UUID
import javax.sql.DataSource

/**
 * A trigger, as the `triggers` column holds it.
 */
final case class TriggerJson(label: String, command: List[String], profile: Option[String], runAs: String)
    derives JsonCodec

given DbCodec[List[TriggerJson]] =
  DbCodec.StringCodec.biMap(
    text => text.fromJson[List[TriggerJson]].fold(why => throw IllegalStateException(s"triggers: $why"), identity),
    _.toJson
  )

/**
 * The live settings a row began from, as the `started_from` column holds them.
 */
final case class StartedFromJson(profile: Option[String], triggers: List[TriggerJson]) derives JsonCodec

given DbCodec[StartedFromJson] =
  DbCodec.StringCodec.biMap(
    text => text.fromJson[StartedFromJson].fold(why => throw IllegalStateException(s"started_from: $why"), identity),
    _.toJson
  )

@Table(PostgresDbType, SqlNameMapper.CamelToSnakeCase)
@SqlName("repositories")
final case class OnboardingEntity(
  @Id id: UUID,
  repository: String,
  profile: Option[String],
  triggers: List[TriggerJson],
  addedBy: UUID,
  addedAt: OffsetDateTime,
  changedAt: OffsetDateTime,
  startedFrom: Option[StartedFromJson]
) derives DbCodec:
  def toDomain: Onboarding =
    this
      .into[Onboarding]
      .withFieldConst(_.settings, Settings(profile, triggers.map(_.transformInto[Trigger])))
      .transform

class OnboardingMagnumAdapter private (using DataSource, SqlLogger) extends OnboardingPort:

  private val repo = Repo[OnboardingEntity, OnboardingEntity, UUID]

  override def add(onboarding: Onboarding): Task[Boolean] =
    import onboarding.*
    sql"""INSERT INTO repositories (id, repository, profile, triggers, added_by, added_at, changed_at, started_from)
          VALUES ($id, $repository, ${settings.profile}, ${json(settings)}::jsonb, $addedBy, $addedAt, $changedAt,
                  ${startedFrom.map(started)}::jsonb)
          ON CONFLICT (added_by, lower(repository)) DO NOTHING""".zUpdate.map(_ == 1)

  override def keep(onboarding: Onboarding): Task[Unit] =
    import onboarding.*
    sql"""INSERT INTO repositories (id, repository, profile, triggers, added_by, added_at, changed_at, started_from)
          VALUES ($id, $repository, ${settings.profile}, ${json(settings)}::jsonb, $addedBy, $addedAt, $changedAt,
                  ${startedFrom.map(started)}::jsonb)
          ON CONFLICT (added_by, lower(repository)) DO UPDATE SET changed_at = EXCLUDED.changed_at""".zUpdate.unit

  override def find(id: UUID): Task[Option[Onboarding]] = repo.zFindById(id).map(_.map(_.toDomain))

  override def list(addedBy: Option[UUID]): Task[List[Onboarding]] =
    sql"""SELECT id, repository, profile, triggers, added_by, added_at, changed_at, started_from
          FROM repositories WHERE ($addedBy::uuid IS NULL OR added_by = $addedBy::uuid)
          ORDER BY lower(repository), added_at, id"""
      .zQuery[OnboardingEntity]
      .map(_.toList.map(_.toDomain))

  override def change(id: UUID, settings: Settings, at: OffsetDateTime): Task[Boolean] =
    sql"""UPDATE repositories SET profile = ${settings.profile}, triggers = ${json(settings)}::jsonb, changed_at = $at
          WHERE id = $id""".zUpdate.map(_ == 1)

  override def startFrom(id: UUID, live: Settings): Task[Unit] =
    sql"UPDATE repositories SET started_from = ${started(live)}::jsonb WHERE id = $id".zUpdate.unit

  override def forget(id: UUID): Task[Unit] = sql"DELETE FROM repositories WHERE id = $id".zUpdate.unit

  override def forgetUnchanged(id: UUID, since: OffsetDateTime): Task[Boolean] =
    sql"DELETE FROM repositories WHERE id = $id AND changed_at = $since".zUpdate.map(_ == 1)

  private def started(live: Settings) = StartedFromJson(live.profile, json(live))

  private def json(settings: Settings): List[TriggerJson] = settings.triggers.map(_.transformInto[TriggerJson])

object OnboardingMagnumAdapter:
  val layer: URLayer[DataSource & SqlLogger, OnboardingPort] = ZLayer.derive[OnboardingMagnumAdapter]
