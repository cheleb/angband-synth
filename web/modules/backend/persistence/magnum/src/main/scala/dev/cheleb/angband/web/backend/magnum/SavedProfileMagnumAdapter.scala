package dev.cheleb.angband.web.backend.magnum

import com.augustnagro.magnum.*
import com.augustnagro.magnum.ziomagnum.*
import dev.cheleb.angband.web.domain.agentprofile.*
import io.scalaland.chimney.dsl.*
import zio.*
import zio.json.*

import java.time.OffsetDateTime
import java.util.UUID
import javax.sql.DataSource

/**
 * A profile's settings, as the `settings` column holds them.
 */
final case class EnvJson(name: String, placeholder: String) derives JsonCodec

final case class ProfileSettingsJson(
  image: Option[String],
  secrets: List[String],
  repositoryScoped: List[String],
  hosts: List[String],
  env: List[EnvJson],
  workspaceSize: Option[String],
  triggers: Boolean,
  harness: Option[String] = None // absent in the rows from before it
) derives JsonCodec

given DbCodec[ProfileSettingsJson] =
  DbCodec.StringCodec.biMap(
    text => text.fromJson[ProfileSettingsJson].fold(why => throw IllegalStateException(s"settings: $why"), identity),
    _.toJson
  )

@Table(PostgresDbType, SqlNameMapper.CamelToSnakeCase)
@SqlName("agent_profiles")
final case class SavedProfileEntity(
  @Id name: String,
  settings: ProfileSettingsJson,
  savedBy: UUID,
  savedAt: OffsetDateTime,
  changedAt: OffsetDateTime,
  startedFrom: Option[ProfileSettingsJson]
) derives DbCodec:
  def toDomain: SavedProfile = this.transformInto[SavedProfile]

class SavedProfileMagnumAdapter private (using DataSource, SqlLogger) extends SavedProfilePort:

  private val repo = Repo[SavedProfileEntity, SavedProfileEntity, String]

  override def add(profile: SavedProfile): Task[Boolean] =
    import profile.*
    sql"""INSERT INTO agent_profiles (name, settings, saved_by, saved_at, changed_at, started_from)
          VALUES ($name, ${json(settings)}::jsonb, $savedBy, $savedAt, $changedAt, ${startedFrom.map(json)}::jsonb)
          ON CONFLICT (name) DO NOTHING""".zUpdate.map(_ == 1)

  override def keep(profile: SavedProfile): Task[Unit] =
    import profile.*
    sql"""INSERT INTO agent_profiles (name, settings, saved_by, saved_at, changed_at, started_from)
          VALUES ($name, ${json(settings)}::jsonb, $savedBy, $savedAt, $changedAt, ${startedFrom.map(json)}::jsonb)
          ON CONFLICT (name) DO UPDATE SET changed_at = EXCLUDED.changed_at""".zUpdate.unit

  override def find(name: String): Task[Option[SavedProfile]] = repo.zFindById(name).map(_.map(_.toDomain))

  override def list: Task[List[SavedProfile]] =
    sql"""SELECT name, settings, saved_by, saved_at, changed_at, started_from FROM agent_profiles ORDER BY name"""
      .zQuery[SavedProfileEntity]
      .map(_.toList.map(_.toDomain))

  override def change(name: String, settings: Settings, by: UUID, at: OffsetDateTime): Task[Boolean] =
    sql"""UPDATE agent_profiles SET settings = ${json(settings)}::jsonb, saved_by = $by, changed_at = $at
          WHERE name = $name""".zUpdate.map(_ == 1)

  override def startFrom(name: String, live: Settings): Task[Unit] =
    sql"UPDATE agent_profiles SET started_from = ${json(live)}::jsonb WHERE name = $name".zUpdate.unit

  override def forget(name: String): Task[Unit] = sql"DELETE FROM agent_profiles WHERE name = $name".zUpdate.unit

  override def forgetUnchanged(name: String, since: OffsetDateTime): Task[Boolean] =
    sql"DELETE FROM agent_profiles WHERE name = $name AND changed_at = $since".zUpdate.map(_ == 1)

  private def json(settings: Settings): ProfileSettingsJson = settings.transformInto[ProfileSettingsJson]

object SavedProfileMagnumAdapter:
  val layer: URLayer[DataSource & SqlLogger, SavedProfilePort] = ZLayer.derive[SavedProfileMagnumAdapter]
