package com.example.maironconsole

import com.example.maironconsole.user.*
import zio.test.*

object SignupSpec extends ZIOSpecDefault:
  def spec = suite("Signup")(
    test("accepts a valid signup") {
      val signup = Signup("Ada", "Lovelace", "ada@example.com", Password("secret"), Password("secret"))
      assertTrue(signup.errorMessages.isEmpty)
    },
    test("rejects mismatching passwords") {
      val signup = Signup("Ada", "Lovelace", "ada@example.com", Password("secret"), Password("other"))
      assertTrue(signup.errorMessages == List("Passwords do not match"))
    }
  )
