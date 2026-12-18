package dev.cheleb.angband.web

import dev.cheleb.angband.web.domain.errors.*
import sttp.model.StatusCode
import zio.test.*

object HttpErrorSpec extends ZIOSpecDefault:
  def spec = suite("HttpError")(
    test("an application error keeps its message") {
      assertTrue(HttpError.encode(NotFoundException("no such agent")) == (StatusCode.NotFound, "no such agent"))
    },
    test("any other error hides its message") {
      val (status, message) = HttpError.encode(RuntimeException("connection to db.internal refused"))
      assertTrue(status == StatusCode.InternalServerError, message == "Internal error")
    }
  )
