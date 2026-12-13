package dev.cheleb.angband.web.backend.magnum

import com.augustnagro.magnum.*
import com.augustnagro.magnum.ziomagnum.*
import dev.cheleb.angband.web.domain.registration.*
import io.scalaland.chimney.dsl.*
import zio.*

import java.time.OffsetDateTime
import java.util.UUID
import javax.sql.DataSource

given DbCodec[RegistrationState] =
  DbCodec.StringCodec.biMap(
    name => RegistrationState.values.find(_.name == name).getOrElse(throw IllegalStateException(s"state $name")),
    _.name
  )

@Table(PostgresDbType, SqlNameMapper.CamelToSnakeCase)
@SqlName("registrations")
final case class RegistrationEntity(
  @Id githubId: Long,
  github: String,
  message: Option[String],
  state: RegistrationState,
  requestedAt: OffsetDateTime,
  decidedAt: Option[OffsetDateTime],
  decidedBy: Option[UUID],
  reason: Option[String]
) derives DbCodec

class RegistrationMagnumAdapter private (using DataSource, SqlLogger) extends RegistrationPort:

  private val repo = Repo[RegistrationEntity, RegistrationEntity, Long]

  override def ask(registration: Registration): Task[Unit] =
    import registration.*
    sql"""INSERT INTO registrations (github_id, github, message, state, requested_at)
          VALUES ($githubId, $github, $message, ${RegistrationState.Waiting: RegistrationState}, $requestedAt)
          ON CONFLICT (github_id) DO UPDATE
          SET github = excluded.github, message = coalesce(excluded.message, registrations.message)
          WHERE registrations.state = 'waiting'""".run.unit

  override def find(githubId: Long): Task[Option[Registration]] =
    repo.zFindById(githubId).map(_.map(_.transformInto[Registration]))

  override def waiting: Task[List[Registration]] =
    sql"""SELECT github_id, github, message, state, requested_at, decided_at, decided_by, reason
          FROM registrations WHERE state = 'waiting' ORDER BY requested_at, github_id"""
      .zQuery[RegistrationEntity]
      .map(_.toList.map(_.transformInto[Registration]))

  override def decide(githubId: Long, decision: Decision): Task[Boolean] =
    import decision.*
    sql"""UPDATE registrations SET state = $state, decided_at = $at, decided_by = $by, reason = $reason
          WHERE github_id = $githubId AND state = 'waiting'""".run.map(_ == 1)

  override def notAUser(githubId: Long, github: String): Task[Unit] =
    sql"DELETE FROM registrations WHERE github_id = $githubId AND state = 'approved'".run *>
      sql"UPDATE registrations SET github = $github WHERE github_id = $githubId AND github <> $github".run.unit

  /**
   * zio-magnum 4.2.1's `zUpdate` runs the statement outside `attempt`: what
   * PostgreSQL refuses would be a defect, and the wait would hold one of ZIO's
   * own threads.
   */
  extension (statement: Frag) private def run: Task[Int] = ZIO.blocking(statement.zUpdate).absorb

object RegistrationMagnumAdapter:
  val layer: URLayer[DataSource & SqlLogger, RegistrationPort] =
    ZLayer.derive[RegistrationMagnumAdapter]
