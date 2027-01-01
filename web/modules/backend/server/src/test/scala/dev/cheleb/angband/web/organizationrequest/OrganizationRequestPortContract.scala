package dev.cheleb.angband.web.organizationrequest

import dev.cheleb.angband.web.domain.organizationrequest.*
import zio.*
import zio.test.{test, *}

import java.time.OffsetDateTime
import java.time.ZoneOffset.UTC
import java.util.UUID

/**
 * What every `OrganizationRequestPort` does: PostgreSQL's, and the tests' own.
 */
object OrganizationRequestPortContract:

  private val monday = OffsetDateTime.of(2027, 1, 4, 10, 0, 0, 0, UTC)
  private val admin  = UUID.fromString("00000000-0000-4000-8000-000000000001")

  private def port[A](f: OrganizationRequestPort => Task[A]) = ZIO.serviceWithZIO[OrganizationRequestPort](f)

  /** An organization and two people no other test has. */
  private val fresh =
    for
      id   <- Random.nextUUID
      a    <- Random.nextUUID
      b    <- Random.nextUUID
      owner = s"Org-${id.toString.take(13)}"
    yield (OrganizationRequest(id, owner, a, "ada", Some("please"), true, monday), b)

  /**
   * PostgreSQL answers in its own time zone.
   */
  private def utc(r: OrganizationRequest) = r.copy(
    requestedAt = r.requestedAt.withOffsetSameInstant(UTC),
    refusedAt = r.refusedAt.map(_.withOffsetSameInstant(UTC))
  )

  val tests: List[Spec[OrganizationRequestPort, Throwable]] = List(
    test("finds what was asked, by its id, its person, and its organization whatever the case") {
      for
        (r, other) <- fresh
        made       <- port(_.ask(r))
        byId       <- port(_.find(r.id))
        theirs     <- port(_.of(r.askedBy))
        nobodys    <- port(_.of(other))
        waits      <- port(_.waitingFor(r.owner.toUpperCase))
        elsewhere  <- port(_.waitingFor(r.owner + "x"))
      yield assertTrue(
        made,
        byId.map(utc).contains(r),
        theirs.map(utc) == List(r),
        nobodys.isEmpty,
        waits.map(utc).contains(r),
        elsewhere.isEmpty
      )
    },
    test("one person waits for an organization: someone else is told no, and nothing changes") {
      for
        (r, other) <- fresh
        id         <- Random.nextUUID
        _          <- port(_.ask(r))
        second     <- port(_.ask(r.copy(id = id, askedBy = other, github = "bob", owner = r.owner.toLowerCase)))
        waits      <- port(_.waitingFor(r.owner))
        others     <- port(_.of(other))
      yield assertTrue(!second, waits.map(_.id).contains(r.id), others.isEmpty)
    },
    test("refused once, its reason kept; asked again, it waits anew") {
      for
        (r, _) <- fresh
        id     <- Random.nextUUID
        _      <- port(_.ask(r))
        first  <- port(_.refuse(r.id, monday.plusHours(1), admin, Some("who are you?")))
        second <- port(_.refuse(r.id, monday.plusHours(2), admin, None))
        late   <- port(_.accepted(r.id))
        kept   <- port(_.find(r.id))
        waits  <- port(_.waitingFor(r.owner))
        again   = r.copy(id = id, message = None, verified = false, requestedAt = monday.plusDays(1))
        _      <- port(_.ask(again))
        theirs <- port(_.of(r.askedBy))
      yield assertTrue(
        (first, second, late) == (true, false, false),
        kept
          .map(utc)
          .contains(
            r.copy(refusedAt = Some(monday.plusHours(1)), refusedBy = Some(admin), reason = Some("who are you?"))
          ),
        waits.isEmpty,
        theirs.map(utc) == List(again)
      )
    },
    test("refused, it leaves its place to someone else; then its person can't take it back") {
      for
        (r, other) <- fresh
        ids        <- Random.nextUUID <*> Random.nextUUID
        _          <- port(_.ask(r))
        _          <- port(_.refuse(r.id, monday, admin, None))
        theirs     <- port(_.ask(r.copy(id = ids._1, askedBy = other)))
        again      <- port(_.ask(r.copy(id = ids._2)))
        kept       <- port(_.find(r.id))
      yield assertTrue(theirs, !again, kept.exists(!_.waits))
    },
    test("accepted, it goes, once") {
      for
        (r, _) <- fresh
        _      <- port(_.ask(r))
        first  <- port(_.accepted(r.id))
        second <- port(_.accepted(r.id))
        gone   <- port(_.find(r.id))
      yield assertTrue((first, second) == (true, false), gone.isEmpty)
    },
    test("only its own person forgets it") {
      for
        (r, other) <- fresh
        _          <- port(_.ask(r))
        no         <- port(_.forget(r.id, other))
        yes        <- port(_.forget(r.id, r.askedBy))
        gone       <- port(_.find(r.id))
      yield assertTrue((no, yes) == (false, true), gone.isEmpty)
    },
    test("lists what waits, the first to ask first") {
      for
        (a, _)  <- fresh
        (b, _)  <- fresh
        (c, _)  <- fresh
        _       <- port(_.ask(a.copy(requestedAt = monday.plusHours(2))))
        _       <- port(_.ask(b.copy(requestedAt = monday.plusHours(1))))
        _       <- port(_.ask(c))
        _       <- port(_.refuse(c.id, monday, admin, None))
        waiting <- port(_.waiting)
      yield assertTrue(waiting.map(_.id).filter(Set(a.id, b.id, c.id)) == List(b.id, a.id))
    }
  )
