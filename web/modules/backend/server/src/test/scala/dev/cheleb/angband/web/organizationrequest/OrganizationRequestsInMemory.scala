package dev.cheleb.angband.web.organizationrequest

import dev.cheleb.angband.web.domain.organizationrequest.*
import zio.*
import zio.test.*

import java.time.OffsetDateTime
import java.util.UUID

/**
 * For the other tests. It follows the same contract as PostgreSQL's.
 */
final class OrganizationRequestsInMemory private (rows: Ref[List[OrganizationRequest]]) extends OrganizationRequestPort:

  override def ask(request: OrganizationRequest): UIO[Boolean] =
    rows.modify { all =>
      def same(r: OrganizationRequest) = r.owner.equalsIgnoreCase(request.owner)
      if all.exists(r => same(r) && r.waits && r.askedBy != request.askedBy) then (false, all)
      else (true, all.filterNot(r => same(r) && r.askedBy == request.askedBy) :+ request)
    }

  override def find(id: UUID): UIO[Option[OrganizationRequest]] = rows.get.map(_.find(_.id == id))

  override def waitingFor(owner: String): UIO[Option[OrganizationRequest]] =
    rows.get.map(_.find(r => r.waits && r.owner.equalsIgnoreCase(owner)))

  override def waiting: UIO[List[OrganizationRequest]] =
    rows.get.map(_.filter(_.waits).sortBy(_.requestedAt.toInstant))

  override def of(askedBy: UUID): UIO[List[OrganizationRequest]] =
    rows.get.map(_.filter(_.askedBy == askedBy).sortBy(_.requestedAt.toInstant))

  override def refuse(id: UUID, at: OffsetDateTime, by: UUID, reason: Option[String]): UIO[Boolean] =
    rows.modify(all =>
      (
        all.exists(r => r.id == id && r.waits),
        all.map(r =>
          if r.id == id && r.waits then r.copy(refusedAt = Some(at), refusedBy = Some(by), reason = reason) else r
        )
      )
    )

  override def accepted(id: UUID): UIO[Boolean] = drop(r => r.id == id && r.waits)

  override def forget(id: UUID, askedBy: UUID): UIO[Boolean] = drop(r => r.id == id && r.askedBy == askedBy)

  private def drop(which: OrganizationRequest => Boolean) =
    rows.modify(all => (all.exists(which), all.filterNot(which)))

object OrganizationRequestsInMemory:
  val layer: ULayer[OrganizationRequestPort] =
    ZLayer(Ref.make(List.empty[OrganizationRequest]).map(OrganizationRequestsInMemory(_)))

object OrganizationRequestsInMemorySpec extends ZIOSpecDefault:
  def spec = suite("the tests' organization requests")(OrganizationRequestPortContract.tests*)
    .provide(OrganizationRequestsInMemory.layer) @@ TestAspect.withLiveRandom
