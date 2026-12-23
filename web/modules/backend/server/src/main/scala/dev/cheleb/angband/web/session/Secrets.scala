package dev.cheleb.angband.web.session

import zio.*

import java.nio.charset.StandardCharsets.US_ASCII
import java.security.{MessageDigest, SecureRandom}
import java.util.Base64

/**
 * The random values a session and a login hang on.
 */
object Secrets:
  private val random  = SecureRandom()
  private val encoder = Base64.getUrlEncoder.withoutPadding

  /**
   * 256 bits, in base64url.
   */
  val make: UIO[String] = ZIO.succeed {
    val bytes = new Array[Byte](32)
    random.nextBytes(bytes)
    encoder.encodeToString(bytes)
  }

  /**
   * PKCE's `S256`.
   */
  def challenge(codeVerifier: String): String =
    encoder.encodeToString(MessageDigest.getInstance("SHA-256").digest(codeVerifier.getBytes(US_ASCII)))

  def same(a: String, b: String): Boolean = MessageDigest.isEqual(a.getBytes(US_ASCII), b.getBytes(US_ASCII))
