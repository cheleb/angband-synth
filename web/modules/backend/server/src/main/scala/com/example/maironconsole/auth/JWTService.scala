package com.example.maironconsole.auth

import com.auth0.jwt.*
import com.auth0.jwt.JWTVerifier.BaseVerification
import com.auth0.jwt.algorithms.Algorithm
import com.example.maironconsole.config.JWTConfig
import com.example.maironconsole.domain.errors.UnauthorizedException
import com.example.maironconsole.domain.user.*
import zio.*

import java.time.Clock as JavaClock
import java.util.UUID

trait JWTService:
  def createToken(user: User): Task[UserToken]
  def verifyToken(token: String): Task[UserID]

class JWTServiceLive private (jwtConfig: JWTConfig, clock: JavaClock) extends JWTService:

  private val CLAIM_EMAIL = "email"

  private val algorithm = Algorithm.HMAC512(jwtConfig.secret)

  private val verifier = JWT
    .require(algorithm)
    .withIssuer(jwtConfig.issuer)
    .asInstanceOf[BaseVerification]
    .build(clock)

  override def createToken(user: User): Task[UserToken] =
    for
      now      <- ZIO.attempt(clock.instant())
      expiresAt = now.plus(jwtConfig.ttl)
      token    <- ZIO.attempt(
                 JWT
                   .create()
                   .withIssuer(jwtConfig.issuer)
                   .withIssuedAt(now)
                   .withExpiresAt(expiresAt)
                   .withSubject(user.id.toString)
                   .withClaim(CLAIM_EMAIL, user.email)
                   .sign(algorithm)
               )
    yield UserToken(user.id, user.email, token, Some(expiresAt.getEpochSecond))

  override def verifyToken(token: String): Task[UserID] =
    ZIO
      .attempt {
        val decoded = verifier.verify(token)
        UserID(User.Id(UUID.fromString(decoded.getSubject())), decoded.getClaim(CLAIM_EMAIL).asString())
      }
      .mapError(e => UnauthorizedException(e.getMessage()))

object JWTServiceLive:
  val layer: URLayer[JWTConfig, JWTService] = ZLayer(
    for
      jwtConfig <- ZIO.service[JWTConfig]
      clock     <- Clock.javaClock
    yield JWTServiceLive(jwtConfig, clock)
  )

  val configuredLayer: TaskLayer[JWTService] = JWTConfig.layer >>> layer
