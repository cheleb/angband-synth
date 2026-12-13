package com.example.maironconsole.auth

import zio.test.*

object HasherSpec extends ZIOSpecDefault:
  def spec = suite("Hasher")(
    test("validates the right password") {
      val hash = Hasher.generatedHash("secret")
      assertTrue(Hasher.validateHash("secret", hash))
    },
    test("rejects a wrong password") {
      val hash = Hasher.generatedHash("secret")
      assertTrue(!Hasher.validateHash("other", hash))
    },
    test("salts every hash") {
      assertTrue(Hasher.generatedHash("secret") != Hasher.generatedHash("secret"))
    }
  )
