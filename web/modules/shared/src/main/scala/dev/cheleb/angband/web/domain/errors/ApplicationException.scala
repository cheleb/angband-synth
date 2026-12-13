package dev.cheleb.angband.web.domain.errors

/**
 * What the browser may be told: its message is shown.
 */
sealed abstract class ApplicationException(message: String) extends RuntimeException(message)

final case class UnauthorizedException(message: String) extends ApplicationException(message)

final case class ForbiddenException(message: String) extends ApplicationException(message)

final case class NotFoundException(message: String) extends ApplicationException(message)

final case class ConflictException(message: String) extends ApplicationException(message)

final case class InvalidException(message: String) extends ApplicationException(message)

final case class UnavailableException(message: String) extends ApplicationException(message)
