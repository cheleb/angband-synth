package dev.cheleb.angband.web.onboarding

import dev.cheleb.angband.web.domain.onboarding.{
  Onboarding,
  OnboardingPort,
  Settings as SavedSettings,
  Trigger as SavedTrigger
}
import zio.*
import zio.test.{test, *}

import java.time.OffsetDateTime
import java.time.ZoneOffset.UTC
import java.util.UUID

/**
 * What every `OnboardingPort` does: PostgreSQL's, and the tests' own.
 */
object OnboardingPortContract:

  private val monday = OffsetDateTime.of(2026, 12, 14, 10, 0, 0, 0, UTC)

  private val settings = SavedSettings(
    Some("orca"),
    List(
      SavedTrigger("angband:implement", List("sh", "-c", "echo \"{{.Task}}\" 'é'\n\\", ""), None, "labeller"),
      SavedTrigger("angband:review", List("orca"), Some("repo-rw"), "federated")
    )
  )

  private def onboarding(by: UUID, repository: String) =
    Random.nextUUID.map(Onboarding(_, repository, settings, by, monday, monday))

  private def port[A](f: OnboardingPort => Task[A]) = ZIO.serviceWithZIO[OnboardingPort](f)

  /**
   * PostgreSQL answers in its own time zone.
   */
  private def utc(o: Onboarding) = o.copy(
    addedAt = o.addedAt.withOffsetSameInstant(UTC),
    changedAt = o.changedAt.withOffsetSameInstant(UTC)
  )

  val tests: List[Spec[OnboardingPort, Throwable]] = List(
    test("gives back what was saved, to the last character") {
      for
        by    <- Random.nextUUID
        saved <- onboarding(by, "Angband/Orca")
        added <- port(_.add(saved))
        found <- port(_.find(saved.id))
        other <- port(_.find(by))
      yield assertTrue(added, found.map(utc).contains(saved), other.isEmpty)
    },
    test("a repository once each, however it's spelled; someone else may have it too") {
      for
        (a, b)  <- Random.nextUUID <*> Random.nextUUID
        first   <- onboarding(a, "angband/orca")
        again   <- onboarding(a, "Angband/ORCA")
        others  <- onboarding(b, "angband/orca")
        answers <- ZIO.foreach(List(first, again, others))(o => port(_.add(o)))
        found   <- port(_.find(again.id))
      yield assertTrue(answers == List(true, false, true), found.isEmpty)
    },
    test("lists one person's, or everyone's, by repository") {
      for
        (a, b) <- Random.nextUUID <*> Random.nextUUID
        rows   <- ZIO.foreach(List(a -> "z/z", a -> "B/b", a -> "a/a", b -> "c/c"))(onboarding(_, _))
        _      <- ZIO.foreachDiscard(rows)(o => port(_.add(o)))
        theirs <- port(_.list(Some(a)))
        all    <- port(_.list(None))
      yield assertTrue(
        theirs.map(_.repository) == List("a/a", "B/b", "z/z"),
        all.filter(o => Set(a, b)(o.addedBy)).map(_.repository) == List("a/a", "B/b", "c/c", "z/z")
      )
    },
    test("changes the settings and when, nothing else, and only of what is there") {
      for
        by      <- Random.nextUUID
        saved   <- onboarding(by, "angband/orca")
        _       <- port(_.add(saved))
        other    = SavedSettings(None, Nil)
        changed <- port(_.change(saved.id, other, monday.plusDays(1)))
        found   <- port(_.find(saved.id))
        _       <- port(_.forget(saved.id))
        gone    <- port(_.find(saved.id))
        late    <- port(_.change(saved.id, other, monday))
      yield assertTrue(
        changed,
        found.map(utc).contains(saved.copy(settings = other, changedAt = monday.plusDays(1))),
        gone.isEmpty,
        !late
      )
    },
    test("keeps what it began from, which can change alone") {
      for
        by    <- Random.nextUUID
        row   <- onboarding(by, "angband/orca").map(_.copy(startedFrom = Some(settings)))
        _     <- port(_.add(row))
        found <- port(_.find(row.id))
        other  = SavedSettings(None, Nil)
        _     <- port(_.startFrom(row.id, other))
        after <- port(_.find(row.id))
      yield assertTrue(
        found.map(utc).contains(row),
        after.map(utc).contains(row.copy(startedFrom = Some(other)))
      )
    },
    test("forgotten only as it was read: not once changed, nor twice") {
      for
        by      <- Random.nextUUID
        row     <- onboarding(by, "angband/orca")
        _       <- port(_.add(row))
        read    <- port(_.find(row.id)).someOrFailException
        _       <- port(_.change(row.id, SavedSettings(None, Nil), monday.plusSeconds(1)))
        early   <- port(_.forgetUnchanged(row.id, read.changedAt))
        changed <- port(_.find(row.id)).someOrFailException
        done    <- port(_.forgetUnchanged(row.id, changed.changedAt))
        twice   <- port(_.forgetUnchanged(row.id, changed.changedAt))
      yield assertTrue(!early, done, !twice)
    },
    test("kept, whatever was there: it's added, or stays as it was, and an older decision to forget it does nothing") {
      for
        by     <- Random.nextUUID
        row    <- onboarding(by, "angband/orca")
        _      <- port(_.keep(row))
        added  <- port(_.find(row.id))
        other  <- onboarding(by, "Angband/ORCA")
        later   = monday.plusSeconds(1)
        _      <- port(_.keep(other.copy(settings = SavedSettings(None, Nil), changedAt = later)))
        stayed <- port(_.list(Some(by)))
        forgot <- port(_.forgetUnchanged(row.id, monday))
      yield assertTrue(added.map(utc).contains(row), stayed.map(utc) == List(row.copy(changedAt = later)), !forgot)
    }
  )
