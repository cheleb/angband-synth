package dev.cheleb.angband.web.backend.magnum

import com.augustnagro.magnum.*
import com.augustnagro.magnum.ziomagnum.*
import dev.cheleb.angband.web.domain.organizationrequest.*
import io.scalaland.chimney.dsl.*
import zio.*

import java.sql.SQLException
import java.time.OffsetDateTime
import java.util.UUID
import javax.sql.DataSource

@Table(PostgresDbType, SqlNameMapper.CamelToSnakeCase)
@SqlName("organization_requests")
final case class OrganizationRequestEntity(
  @Id id: UUID,
  owner: String,
  askedBy: UUID,
  github: String,
  message: Option[String],
  verified: Boolean,
  requestedAt: OffsetDateTime,
  refusedAt: Option[OffsetDateTime],
  refusedBy: Option[UUID],
  reason: Option[String]
) derives DbCodec

class OrganizationRequestMagnumAdapter private (using DataSource, SqlLogger) extends OrganizationRequestPort:

  import OrganizationRequestMagnumAdapter.*

  private val repo = Repo[OrganizationRequestEntity, OrganizationRequestEntity, UUID]

  override def ask(request: OrganizationRequest): Task[Boolean] =
    import request.*
    sql"""INSERT INTO organization_requests (id, owner, asked_by, github, message, verified, requested_at)
          VALUES ($id, $owner, $askedBy, $github, $message, $verified, $requestedAt)
          ON CONFLICT (asked_by, lower(owner)) DO UPDATE
          SET id = excluded.id, owner = excluded.owner, github = excluded.github, message = excluded.message,
              verified = excluded.verified, requested_at = excluded.requested_at,
              refused_at = NULL, refused_by = NULL, reason = NULL""".zUpdate
      .as(true)
      .catchSome { case failure if someoneWaits(failure) => ZIO.succeed(false) }

  override def find(id: UUID): Task[Option[OrganizationRequest]] = repo.zFindById(id).map(_.map(domain))

  override def waitingFor(owner: String): Task[Option[OrganizationRequest]] =
    sql"""SELECT id, owner, asked_by, github, message, verified, requested_at, refused_at, refused_by, reason
          FROM organization_requests WHERE lower(owner) = lower($owner) AND refused_at IS NULL"""
      .zQuery[OrganizationRequestEntity]
      .map(_.headOption.map(domain))

  override def waiting: Task[List[OrganizationRequest]] =
    sql"""SELECT id, owner, asked_by, github, message, verified, requested_at, refused_at, refused_by, reason
          FROM organization_requests WHERE refused_at IS NULL ORDER BY requested_at, id"""
      .zQuery[OrganizationRequestEntity]
      .map(_.toList.map(domain))

  override def of(askedBy: UUID): Task[List[OrganizationRequest]] =
    sql"""SELECT id, owner, asked_by, github, message, verified, requested_at, refused_at, refused_by, reason
          FROM organization_requests WHERE asked_by = $askedBy ORDER BY requested_at, id"""
      .zQuery[OrganizationRequestEntity]
      .map(_.toList.map(domain))

  override def refuse(id: UUID, at: OffsetDateTime, by: UUID, reason: Option[String]): Task[Boolean] =
    sql"""UPDATE organization_requests SET refused_at = $at, refused_by = $by, reason = $reason
          WHERE id = $id AND refused_at IS NULL""".zUpdate.map(_ == 1)

  override def accepted(id: UUID): Task[Boolean] =
    sql"DELETE FROM organization_requests WHERE id = $id AND refused_at IS NULL".zUpdate.map(_ == 1)

  override def forget(id: UUID, askedBy: UUID): Task[Boolean] =
    sql"DELETE FROM organization_requests WHERE id = $id AND asked_by = $askedBy".zUpdate.map(_ == 1)

  private def domain(e: OrganizationRequestEntity) = e.transformInto[OrganizationRequest]

object OrganizationRequestMagnumAdapter:

  /**
   * The index that lets one person wait for an organization refused it:
   * PostgreSQL's unique_violation.
   */
  private def someoneWaits(failure: Throwable): Boolean =
    Iterator
      .iterate(failure)(_.getCause)
      .takeWhile(_ != null)
      .take(10)
      .exists {
        case e: SQLException =>
          e.getSQLState == "23505" && e.getMessage.contains("organization_requests_one_waits")
        case _ => false
      }

  val layer: URLayer[DataSource & SqlLogger, OrganizationRequestPort] = ZLayer.derive[OrganizationRequestMagnumAdapter]
