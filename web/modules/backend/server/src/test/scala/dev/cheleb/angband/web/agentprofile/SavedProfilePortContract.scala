package dev.cheleb.angband.web.agentprofile

import dev.cheleb.angband.web.domain.agentprofile.*
import zio.*
import zio.test.{test, *}

import java.time.OffsetDateTime
import java.time.ZoneOffset.UTC
import java.util.UUID

/**
 * What every `SavedProfilePort` does: PostgreSQL's, and the tests' own.
 */
object SavedProfilePortContract:

  private val monday = OffsetDateTime.of(2026, 12, 14, 10, 0, 0, 0, UTC)
  private val alice  = UUID.fromString("a11ce000-0000-4000-8000-000000000001")
  private val dave   = UUID.fromString("da7e0000-0000-4000-8000-000000000004")
  private val sbt    = Settings(
    Some("example.org/sbt:1"),
    List("GITHUB_APP_RW"),
    List("GITHUB_APP_RW"),
    List("github.com", "repo.scala-sbt.org"),
    List(EnvVar("GH_TOKEN", "ANGBAND_PH_GITHUB_APP_RW")),
    Some("10Gi"),
    true,
    Some("other")
  )
  private val minimal = Settings(None, Nil, Nil, List("github.com"), Nil, None, false)

  private def port[A](f: SavedProfilePort => Task[A]) = ZIO.serviceWithZIO[SavedProfilePort](f)

  /**
   * PostgreSQL answers in its own time zone.
   */
  private def utc(p: SavedProfile) =
    p.copy(savedAt = p.savedAt.withOffsetSameInstant(UTC), changedAt = p.changedAt.withOffsetSameInstant(UTC))

  /**
   * Each test's own names: the database is shared.
   */
  private def named(what: String) = Random.nextUUID.map(id => s"$what-${id.toString.take(8)}")

  val tests: List[Spec[SavedProfilePort, Throwable]] = List(
    test("saved, it's found as it was, its settings whole") {
      for
        name  <- named("sbt")
        added <- port(_.add(SavedProfile(name, sbt, alice, monday, monday)))
        found <- port(_.find(name))
        none  <- port(_.find(name + "-not"))
      yield assertTrue(added, found.map(utc).contains(SavedProfile(name, sbt, alice, monday, monday)), none.isEmpty)
    },
    test("one per name: the second is refused, and changes nothing") {
      for
        name  <- named("twice")
        _     <- port(_.add(SavedProfile(name, sbt, alice, monday, monday)))
        again <- port(_.add(SavedProfile(name, minimal, dave, monday, monday)))
        found <- port(_.find(name))
      yield assertTrue(!again, found.map(_.settings).contains(sbt))
    },
    test("changed, it says who changed it last, and when") {
      for
        name    <- named("changed")
        _       <- port(_.add(SavedProfile(name, sbt, alice, monday, monday)))
        later    = monday.plusDays(1)
        changed <- port(_.change(name, minimal, dave, later))
        found   <- port(_.find(name))
        gone    <- port(_.change(name + "-not", minimal, dave, later))
      yield assertTrue(
        changed,
        !gone,
        found.map(utc).contains(SavedProfile(name, minimal, dave, monday, later))
      )
    },
    test("listed by name; forgotten, it's gone") {
      for
        b    <- named("b")
        a    <- named("a")
        _    <- port(_.add(SavedProfile(b, sbt, alice, monday, monday)))
        _    <- port(_.add(SavedProfile(a, minimal, alice, monday, monday)))
        all  <- port(_.list).map(_.map(_.name).filter(n => n == a || n == b))
        _    <- port(_.forget(a))
        left <- port(_.find(a))
      yield assertTrue(all == List(a, b), left.isEmpty)
    },
    test("keeps what it began from, which can change alone") {
      for
        name  <- named("from")
        row    = SavedProfile(name, sbt, alice, monday, monday, Some(minimal))
        _     <- port(_.add(row))
        found <- port(_.find(name))
        _     <- port(_.startFrom(name, sbt))
        after <- port(_.find(name))
      yield assertTrue(found.map(utc).contains(row), after.map(utc).contains(row.copy(startedFrom = Some(sbt))))
    },
    test("forgotten only as it was read: not once changed, nor twice") {
      for
        name    <- named("unchanged")
        _       <- port(_.add(SavedProfile(name, sbt, alice, monday, monday)))
        read    <- port(_.find(name)).someOrFailException
        _       <- port(_.change(name, minimal, dave, monday.plusSeconds(1)))
        early   <- port(_.forgetUnchanged(name, read.changedAt))
        changed <- port(_.find(name)).someOrFailException
        done    <- port(_.forgetUnchanged(name, changed.changedAt))
        twice   <- port(_.forgetUnchanged(name, changed.changedAt))
      yield assertTrue(!early, done, !twice)
    },
    test("kept, whatever was there: it's added, or stays as it was, and an older decision to forget it does nothing") {
      for
        name   <- named("kept")
        row     = SavedProfile(name, sbt, alice, monday, monday)
        _      <- port(_.keep(row))
        added  <- port(_.find(name))
        later   = monday.plusSeconds(1)
        _      <- port(_.keep(SavedProfile(name, minimal, dave, later, later)))
        stayed <- port(_.find(name))
        forgot <- port(_.forgetUnchanged(name, monday))
      yield assertTrue(added.map(utc).contains(row), stayed.map(utc).contains(row.copy(changedAt = later)), !forgot)
    }
  )
