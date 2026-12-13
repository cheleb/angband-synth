package dev.cheleb.angband.web.domain.errors

sealed abstract class ApplicationException(message: String) extends RuntimeException(message)

final case class UnauthorizedException(message: String) extends ApplicationException(message)

final case class NotFoundException(message: String) extends ApplicationException(message)
