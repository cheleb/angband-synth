package dev.cheleb.angband.web.http.endpoints

import dev.cheleb.angband.web.{BaseEndpoint, Pages}
import dev.cheleb.angband.web.personal.*
import sttp.tapir.*
import sttp.tapir.json.zio.*

/**
 * The user's own settings. A secret's value only ever comes in.
 */
object PersonalEndpoint extends BaseEndpoint:

  private val settings = baseEndpoint.tag("settings").in(Pages.settings)

  /**
   * A personal secret's name: `^[A-Z][A-Z0-9_]*$` in `api/openapi.yaml`.
   */
  private val secret = path[String]("secret").validate(Validator.pattern[String]("[A-Z][A-Z0-9_]*"))

  val get: PublicEndpoint[Unit, Throwable, Personal, Any] = settings
    .name("settings")
    .get
    .out(jsonBody[Personal])
    .description("The user's default credentials and personal secrets, by name: never a value")

  val choose: PublicEndpoint[Defaults, Throwable, Unit, Any] = settings
    .name("default credentials")
    .put
    .in("credentials")
    .in(jsonBody[Defaults])
    .description("Choose the credential each provider uses, unless an agent is started with another")

  val store: PublicEndpoint[(String, SecretValue), Throwable, Unit, Any] = settings
    .name("store a secret")
    .put
    .in("secrets" / secret)
    .in(
      jsonBody[SecretValue]
        .validate(
          Validator.custom(
            v => ValidationResult.validWhen(v.value.nonEmpty && v.value.length <= SecretValue.maxLength),
            Some("a value, 16384 characters at most")
          )
        )
    )
    .description("Store the user's value of a personal secret, in place of the one before")

  val forget: PublicEndpoint[String, Throwable, Unit, Any] = settings
    .name("delete a secret")
    .delete
    .in("secrets" / secret)
    .description("Delete the user's value of a personal secret")
