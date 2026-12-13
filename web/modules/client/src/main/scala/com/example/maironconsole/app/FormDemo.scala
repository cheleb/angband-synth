package com.example.maironconsole.app

import com.raquo.laminar.api.L.*
import dev.cheleb.scalamigen.*

final case class Contact(name: String, age: Int, newsletter: Boolean)

/**
 * laminar-form-derivation: a form generated from a case class, rendered with
 * the configured WidgetFactory (see package.scala).
 */
object FormDemo:

  def apply(): HtmlElement =
    val contact = Var(Contact("Ada", 36, newsletter = true))
    div(
      cls := "panel",
      h2("Form derived from a case class"),
      contact.asForm,
      p(child.text <-- contact.signal.map(_.toString))
    )
