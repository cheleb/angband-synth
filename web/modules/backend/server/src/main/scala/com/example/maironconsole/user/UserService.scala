package com.example.maironconsole.user

import com.example.maironconsole.auth.Hasher
import com.example.maironconsole.domain.errors.*
import com.example.maironconsole.domain.user.*
import com.example.maironconsole.domain.user.ports.UserPersistencePort
import zio.*

import java.time.OffsetDateTime

trait UserService:
  def register(signup: Signup): Task[User]
  def login(email: String, password: String): Task[User]
  def getProfile(userId: UserID): Task[User]

class UserServiceLive private (userRepository: UserPersistencePort) extends UserService:

  override def register(signup: Signup): Task[User] =
    for
      _ <- ZIO
             .fail(IllegalArgumentException(signup.errorMessages.mkString(", ")))
             .when(signup.errorMessages.nonEmpty)
      existing <- userRepository.findByEmail(signup.email)
      _        <- ZIO.fail(UserAlreadyExistsException()).when(existing.isDefined)
      user     <- userRepository.create(
                NewUser(
                  firstname = signup.firstname,
                  lastname = signup.lastname,
                  email = signup.email,
                  hashedPassword = Hasher.generatedHash(signup.password),
                  creationDate = OffsetDateTime.now()
                )
              )
    yield user

  override def login(email: String, password: String): Task[User] =
    userRepository
      .findByEmail(email)
      .map(_.filter(user => Hasher.validateHash(password, user.hashedPassword)))
      .someOrFail(InvalidCredentialsException())

  override def getProfile(userId: UserID): Task[User] =
    userRepository
      .findByEmail(userId.email)
      .someOrFail(UserNotFoundException(userId.email))

object UserServiceLive:
  val layer: URLayer[UserPersistencePort, UserService] = ZLayer.derive[UserServiceLive]
