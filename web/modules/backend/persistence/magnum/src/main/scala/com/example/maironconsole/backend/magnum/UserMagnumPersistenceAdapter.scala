package com.example.maironconsole.backend.magnum

import com.augustnagro.magnum.*
import com.augustnagro.magnum.ziomagnum.*
import com.example.maironconsole.domain.user.*
import com.example.maironconsole.domain.user.ports.UserPersistencePort
import io.scalaland.chimney.dsl.*
import zio.*

import java.time.OffsetDateTime
import javax.sql.DataSource

@Table(PostgresDbType, SqlNameMapper.CamelToSnakeCase)
@SqlName("users")
final case class NewUserEntity(
  firstname: String,
  lastname: String,
  email: String,
  hashedPassword: String,
  creationDate: OffsetDateTime
) derives DbCodec

@Table(PostgresDbType, SqlNameMapper.CamelToSnakeCase)
@SqlName("users")
final case class UserEntity(
  @Id id: User.Id,
  firstname: String,
  lastname: String,
  email: String,
  hashedPassword: String,
  creationDate: OffsetDateTime
) derives DbCodec

object UserEntity extends UUIDMapper[User.Id](identity, User.Id.apply)

class UserMagnumPersistenceAdapterLive private (using DataSource, SqlLogger) extends UserPersistencePort:

  import UserEntity.given

  private val repo = Repo[NewUserEntity, UserEntity, User.Id]

  override def create(user: NewUser): Task[User] =
    repo.zInsertReturning(user.transformInto[NewUserEntity]).map(_.transformInto[User])

  override def getById(id: User.Id): Task[Option[User]] =
    repo.zFindById(id).map(_.map(_.transformInto[User]))

  override def findByEmail(email: String): Task[Option[User]] =
    repo
      .zFindAll(Spec[UserEntity].where(sql"email = $email"))
      .map(_.headOption.map(_.transformInto[User]))

object UserMagnumPersistenceAdapterLive:
  val layer: URLayer[DataSource & SqlLogger, UserPersistencePort] =
    ZLayer.derive[UserMagnumPersistenceAdapterLive]
