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

  override def add(registration: Registration): Task[Unit] =
    repo.zInsert(registration.transformInto[RegistrationEntity]).unit

  override def find(githubId: Long): Task[Option[Registration]] =
    repo.zFindById(githubId).map(_.map(_.transformInto[Registration]))

object RegistrationMagnumAdapter:
  val layer: URLayer[DataSource & SqlLogger, RegistrationPort] =
    ZLayer.derive[RegistrationMagnumAdapter]
