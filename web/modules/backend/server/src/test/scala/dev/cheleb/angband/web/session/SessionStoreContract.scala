package dev.cheleb.angband.web.session

import dev.cheleb.angband.web.domain.session.SessionStore
import zio.*
import zio.test.{test, *}

/**
 * What every `SessionStore` does. `make` gives a new one, empty.
 */
object SessionStoreContract:

  def tests(make: Task[SessionStore[String]]): List[Spec[Any, Throwable]] = List(
    test("gives what it was given, as often as asked") {
      for
        store <- make
        _     <- store.put("k", "v", 1.hour)
        found <- store.get("k") <*> store.get("k") <*> store.get("other")
      yield assertTrue(found == (Some("v"), Some("v"), None))
    },
    test("replaces what a key had") {
      for
        store <- make
        _     <- store.put("k", "old", 1.hour) *> store.put("k", "new", 1.hour)
        found <- store.get("k")
      yield assertTrue(found.contains("new"))
    },
    test("forgets what has expired") {
      for
        store  <- make
        _      <- store.put("short", "v", 1.minute) *> store.put("long", "v", 1.hour)
        _      <- TestClock.adjust(1.minute)
        found  <- store.get("short") <*> store.take("short")
        remain <- store.get("long")
      yield assertTrue(found == (None, None), remain.contains("v"))
    },
    test("gives it to only one of those who take it") {
      for
        store <- make
        _     <- store.put("k", "v", 1.hour)
        taken <- ZIO.foreachPar(1 to 50)(_ => store.take("k"))
        found <- store.get("k")
      yield assertTrue(taken.flatten == Vector("v"), found.isEmpty)
    }
  )
