package dev.cheleb.angband.web.session

import dev.cheleb.angband.web.domain.session.InMemorySessionStore
import zio.*
import zio.test.*

object InMemorySessionStoreSpec extends ZIOSpecDefault:
  def spec = suite("sessions in memory")(
    SessionStoreContract.tests(InMemorySessionStore.make()) :+
      test("full, the one closest to its end makes room") {
        for
          store <- InMemorySessionStore.make[String](limit = 2)
          _     <- store.put("a", "a", 2.hours) *> store.put("b", "b", 1.hour) *> store.put("c", "c", 3.hours)
          found <- ZIO.foreach(List("a", "b", "c"))(store.get)
        yield assertTrue(found == List(Some("a"), None, Some("c")))
      }*
  )
