package com.example.maironconsole.domain.errors

sealed abstract class ApplicationException(message: String) extends RuntimeException(message)

final case class UnauthorizedException(message: String) extends ApplicationException(message)

final case class NotFoundException(message: String) extends ApplicationException(message)

final case class InvalidCredentialsException() extends ApplicationException("Invalid credentials")

final case class UserAlreadyExistsException() extends ApplicationException("User already exists")

final case class UserNotFoundException(email: String) extends ApplicationException(s"User $email not found")
