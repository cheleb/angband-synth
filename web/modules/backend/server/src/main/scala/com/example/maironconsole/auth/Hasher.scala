package com.example.maironconsole.auth

import java.security.MessageDigest
import java.security.SecureRandom
import javax.crypto.SecretKeyFactory
import javax.crypto.spec.PBEKeySpec

/**
 * PBKDF2 password hashing. Stored format: `iterations:salt:hash` (hex).
 */
object Hasher:

  private val PBKDF2_ALGORITHM  = "PBKDF2WithHmacSHA512"
  private val PBKDF2_ITERATIONS = 210_000
  private val SALT_BYTE_SIZE    = 24
  private val HASH_BYTE_SIZE    = 32

  private val skf: SecretKeyFactory = SecretKeyFactory.getInstance(PBKDF2_ALGORITHM)

  private def pbkdf2(password: Array[Char], salt: Array[Byte], iterations: Int, nBytes: Int): Array[Byte] =
    skf.generateSecret(PBEKeySpec(password, salt, iterations, nBytes * 8)).getEncoded()

  private def toHex(array: Array[Byte]): String = array.map("%02X".format(_)).mkString

  private def fromHex(hex: String): Array[Byte] =
    hex.sliding(2, 2).toArray.map(Integer.parseInt(_, 16).toByte)

  def generatedHash(password: String): String =
    val salt = Array.ofDim[Byte](SALT_BYTE_SIZE)
    SecureRandom().nextBytes(salt)
    val hash = pbkdf2(password.toCharArray(), salt, PBKDF2_ITERATIONS, HASH_BYTE_SIZE)
    s"$PBKDF2_ITERATIONS:${toHex(salt)}:${toHex(hash)}"

  def validateHash(password: String, stored: String): Boolean =
    stored.split(":") match
      case Array(iterations, salt, hash) =>
        val expected = fromHex(hash)
        val actual   = pbkdf2(password.toCharArray(), fromHex(salt), iterations.toInt, expected.length)
        MessageDigest.isEqual(actual, expected)
      case _ => false
