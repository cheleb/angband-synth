package dev.cheleb.angband.web.registration

import dev.cheleb.angband.web.domain.registration.*
import zio.*
import zio.test.{test, *}

import java.time.OffsetDateTime
import java.time.ZoneOffset.UTC
import java.util.UUID

/**
 * What every `RegistrationPort` does: PostgreSQL's, and the tests' own.
 */
object RegistrationPortContract:

  private val monday = OffsetDateTime.of(2026, 12, 14, 10, 0, 0, 0, UTC)
  private val admin  = UUID.fromString("00000000-0000-4000-8000-000000000001")

  def registration(githubId: Long, message: Option[String] = Some("hello")) =
    Registration(githubId, "ada", message, RegistrationState.Waiting, monday)

  private val newId = Random.nextLongBetween(1, Long.MaxValue)

  private def port[A](f: RegistrationPort => Task[A]) = ZIO.serviceWithZIO[RegistrationPort](f)

  /**
   * PostgreSQL answers in its own time zone.
   */
  private def utc(r: Registration) = r.copy(
    requestedAt = r.requestedAt.withOffsetSameInstant(UTC),
    decidedAt = r.decidedAt.map(_.withOffsetSameInstant(UTC))
  )

  val tests: List[Spec[RegistrationPort, Throwable]] = List(
    test("finds who asked, and nobody else") {
      for
        id    <- newId
        _     <- port(_.ask(registration(id)))
        found <- port(_.find(id))
        other <- port(_.find(-1))
      yield assertTrue(found.map(utc).contains(registration(id)), other.isEmpty)
    },
    test("asking again keeps one's place, and the message unless there's a new one") {
      for
        id    <- newId
        _     <- port(_.ask(registration(id)))
        _     <- port(_.ask(registration(id, None).copy(github = "ada2", requestedAt = monday.plusDays(1))))
        once  <- port(_.find(id))
        _     <- port(_.ask(registration(id, Some("me again"))))
        twice <- port(_.find(id))
      yield assertTrue(
        once.map(utc).contains(registration(id).copy(github = "ada2")),
        twice.flatMap(_.message).contains("me again")
      )
    },
    test("lists who is waiting, the first to ask first") {
      for
        (a, b, c) <- newId <*> newId <*> newId
        _         <- port(_.ask(registration(a).copy(requestedAt = monday.plusHours(2))))
        _         <- port(_.ask(registration(b).copy(requestedAt = monday.plusHours(1))))
        _         <- port(_.ask(registration(c)))
        _         <- port(_.decide(c, Decision(RegistrationState.Refused, monday, admin)))
        waiting   <- port(_.waiting)
      yield assertTrue(waiting.map(_.githubId).filter(Set(a, b, c)) == List(b, a))
    },
    test("only the first decision counts, and asking again doesn't change it") {
      val refusal = Decision(RegistrationState.Refused, monday.plusHours(1), admin, Some("who are you?"))
      for
        id     <- newId
        nobody <- port(_.decide(id, refusal))
        _      <- port(_.ask(registration(id)))
        first  <- port(_.decide(id, refusal))
        second <- port(_.decide(id, Decision(RegistrationState.Approved, monday, admin)))
        _      <- port(_.ask(registration(id, Some("please"))))
        found  <- port(_.find(id))
      yield assertTrue(
        (nobody, first, second) == (false, true, false),
        found
          .map(utc)
          .contains(
            registration(id).copy(
              state = RegistrationState.Refused,
              decidedAt = Some(refusal.at),
              decidedBy = Some(admin),
              reason = refusal.reason
            )
          )
      )
    },
    test("an account that isn't a user: its approval is forgotten, nothing else is, and its handle follows") {
      for
        (a, b, c) <- newId <*> newId <*> newId
        _         <- ZIO.foreachDiscard(List(a, b, c))(id => port(_.ask(registration(id))))
        _         <- port(_.decide(a, Decision(RegistrationState.Approved, monday, admin)))
        _         <- port(_.decide(b, Decision(RegistrationState.Refused, monday, admin)))
        _         <- ZIO.foreachDiscard(List(a, b, c))(id => port(_.notAUser(id, "lovelace")))
        found     <- ZIO.foreach(List(a, b, c))(id => port(_.find(id)))
      yield assertTrue(
        found.map(_.map(r => (r.github, r.state))) == List(
          None,
          Some(("lovelace", RegistrationState.Refused)),
          Some(("lovelace", RegistrationState.Waiting))
        )
      )
    }
  )
