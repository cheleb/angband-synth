package dev.cheleb.angband.web.app

import com.raquo.laminar.api.L.*

/**
 * A harness's icon, beside what runs it: its logo where its owner lets us, or
 * one of our own. One that has none here is named by the text only: angband-api
 * may know harnesses this page doesn't.
 */
object HarnessLogo:

  private val known = Set("claude", "antigravity")

  def apply(harness: String): Option[HtmlElement] =
    Option.when(known.contains(harness))(
      img(cls := "harness-logo", src := s"/img/harness/$harness.svg", alt := harness, title := harness)
    )

  /** Several, each once, in order of name. */
  def all(harnesses: Iterable[String]): List[HtmlElement] = harnesses.toList.distinct.sorted.flatMap(apply)

  /**
   * The logo, then the name: the logo says nothing more to who can't see it.
   */
  def named(harness: String): HtmlElement =
    span(cls := "harness-named", apply(harness).map(_.amend(alt := "")), harness)
