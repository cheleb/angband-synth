package dev.cheleb.angband.web.app

import com.raquo.laminar.api.L.*

/**
 * What the pages' forms share.
 */
object Forms:

  def field(name: String, control: HtmlElement, help: Modifier[HtmlElement]*): HtmlElement =
    label(cls := "repository-field", span(name), control, help)

  /**
   * One of `all` (value, text).
   */
  def choice(all: List[(String, String)], chosen: Var[String]): HtmlElement =
    select(
      cls := "scene-field",
      all.map((word, text) => option(value := word, selected <-- chosen.signal.map(_ == word), text)),
      onChange.mapToValue --> chosen.writer
    )

  /**
   * A form that stays closed, behind a button of that name, until asked for.
   * `said`: its name aloud, when several are alike.
   */
  def opening(name: String, said: String = "")(form: => HtmlElement): HtmlElement =
    val open = Var(false)
    div(
      cls := "opening",
      child <-- open.signal.map {
        case false =>
          button(
            typ        := "button",
            cls        := "scene-button secondary",
            aria.label := Option(said).filter(_.nonEmpty).getOrElse(name),
            name,
            onClick.mapTo(true) --> open.writer
          )
        case true =>
          div(
            form,
            div(
              cls := "request-actions",
              button(typ := "button", cls := "scene-button secondary", "Close", onClick.mapTo(false) --> open.writer)
            )
          )
      }
    )

  /**
   * A button that asks first, in the page: `question`, then what can be
   * answered, and *Cancel*.
   */
  def asking(name: String, error: Observer[Option[String]])(question: Modifier[HtmlElement]*)(
    answers: HtmlElement*
  ): HtmlElement =
    val asked = Var(false)
    div(
      cls := "asking",
      child <-- asked.signal.map {
        case false =>
          button(
            typ := "button",
            cls := "scene-button secondary",
            name,
            onClick --> { _ =>
              error.onNext(None)
              asked.set(true)
            }
          )
        case true =>
          div(
            cls        := "agent-question",
            role       := "group",
            aria.label := name,
            question,
            div(
              cls := "request-actions",
              answers,
              button(typ := "button", cls := "scene-button secondary", "Cancel", onClick.mapTo(false) --> asked.writer)
            )
          )
      }
    )
