package com.example.maironconsole.app.auth

import com.raquo.laminar.api.L.*
import dev.cheleb.ziotapir.*
import dev.cheleb.ziotapir.laminar.*
import com.example.maironconsole.app.ServerStatus
import com.example.maironconsole.user.*

/**
 * The form stands below the painted title of the home page scene
 * (`/img/angband.webp`). See the "Scene pages" section of `style.css`.
 */
object SignupPage:

  def apply(): HtmlElement =
    val signup     = Var(Signup.empty)
    val createdBus = EventBus[UserView]()
    val errorBus   = EventBus[Throwable]()
    // Until the next change of the form.
    val serverError = EventStream
      .merge(errorBus.events.map(e => Some(e.getMessage())), signup.signal.changes.mapTo(None))
      .startWith(None)
    val errors = signup.signal.combineWith(serverError).map((form, error) => error.fold(formErrors(form))(List(_)))
    div(
      cls := "scene-page signup-page",
      div(
        cls := "scene",
        div(
          cls := "signup-panel",
          child <-- createdBus.events.map(welcome).startWith(signupForm(signup, errors, createdBus, errorBus))
        ),
        div(cls := "scene-status", "Server status ", ServerStatus())
      )
    )

  private def signupForm(
    signup: Var[Signup],
    errors: Signal[List[String]],
    createdBus: EventBus[UserView],
    errorBus: EventBus[Throwable]
  ): HtmlElement =
    form(
      h1("Create your account"),
      div(
        cls := "signup-names",
        field(signup, "First name", "given-name")(_.firstname, (s, v) => s.copy(firstname = v)),
        field(signup, "Last name", "family-name")(_.lastname, (s, v) => s.copy(lastname = v))
      ),
      field(signup, "Email", "email")(_.email, (s, v) => s.copy(email = v)),
      field(signup, "Password", "new-password", "password")(_.password, (s, v) => s.copy(password = Password(v))),
      field(signup, "Confirm password", "new-password", "password")(
        _.passwordConfirmation,
        (s, v) => s.copy(passwordConfirmation = Password(v))
      ),
      div(
        cls  := "signup-errors",
        role := "alert",
        children <-- errors.map(_.map(message => div(message)))
      ),
      button(
        typ := "submit",
        cls := "scene-button",
        "Create account",
        disabled <-- signup.signal.map(_.errorMessages.nonEmpty)
      ),
      p("Already have an account? ", a(href := "/login", "Log in")),
      onSubmit.preventDefault --> { _ =>
        UserEndpoint.create(signup.now()).emit(createdBus, errorBus)
      }
    )

  private def welcome(user: UserView): HtmlElement =
    div(
      cls  := "signup-welcome",
      role := "status",
      h1(s"Welcome ${user.firstname}!"),
      p("Your account is ready."),
      a(cls := "scene-button", href := "/login", "Log in")
    )

  /**
   * Nothing before the user reaches the email and the passwords, the only
   * fields with rules.
   */
  private def formErrors(form: Signup): List[String] =
    if form.email.isEmpty && form.password.isEmpty && form.passwordConfirmation.isEmpty then Nil
    else form.errorMessages

  private def field(signup: Var[Signup], name: String, complete: String, inputType: String = "text")(
    read: Signup => String,
    write: (Signup, String) => Signup
  ) =
    label(
      name,
      div(
        cls := "scene-field",
        input(
          typ          := inputType,
          autoComplete := complete,
          controlled(
            value <-- signup.signal.map(read),
            onInput.mapToValue --> signup.updater[String](write)
          )
        )
      )
    )
