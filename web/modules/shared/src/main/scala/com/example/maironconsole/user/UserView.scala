package com.example.maironconsole.user

import com.example.maironconsole.domain.user.User
import sttp.tapir.Schema
import sttp.tapir.SchemaType.SString
import zio.json.*

import java.time.OffsetDateTime

opaque type Password <: String = String

object Password:
  def apply(password: String): Password = password

  given JsonCodec[Password] = JsonCodec.string
  given Schema[Password]    = Schema.string

/**
 * Sign-up request, sent by the client.
 */
final case class Signup(
  firstname: String,
  lastname: String,
  email: String,
  password: Password,
  passwordConfirmation: Password
) derives JsonCodec,
      Schema:
  def errorMessages: List[String] = Signup.validate(this)

object Signup:
  private val emailRegex = "^[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\\.[A-Za-z0-9]{2,}$".r

  val empty: Signup = Signup("", "", "", Password(""), Password(""))

  def isValidEmail(email: String): Boolean = emailRegex.matches(email)

  def validate(signup: Signup): List[String] =
    val emailErrors    = if isValidEmail(signup.email) then Nil else List("Invalid email format")
    val passwordErrors =
      if signup.password.isEmpty then List("Password is required")
      else if signup.password == signup.passwordConfirmation then Nil
      else List("Passwords do not match")
    emailErrors ++ passwordErrors

/**
 * A user as exposed by the API (no password hash).
 */
final case class UserView(
  id: User.Id,
  firstname: String,
  lastname: String,
  email: String,
  creationDate: OffsetDateTime
) derives JsonCodec,
      Schema

object UserView:
  given JsonCodec[User.Id] = JsonCodec.uuid.transform(User.Id(_), identity)
  given Schema[User.Id]    = Schema(SString[User.Id]()).format("uuid")
