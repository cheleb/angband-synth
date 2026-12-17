package dev.cheleb.angband.web.onboarding

/**
 * A command as people read and write it: one argument on each line, and nothing
 * to quote, as no shell reads it. Inside an argument, `\n` is a line break and
 * `\\` a backslash; `\e` alone is an empty argument. Empty lines are left out.
 */
object CommandText:

  def show(command: List[String]): String =
    command.map(a => if a.isEmpty then "\\e" else a.replace("\\", "\\\\").replace("\n", "\\n")).mkString("\n")

  def read(text: String): List[String] =
    text.linesIterator.filter(_.trim.nonEmpty).map(line => if line == "\\e" then "" else unescape(line.toList)).toList

  private def unescape(line: List[Char]): String =
    val out = StringBuilder()
    @annotation.tailrec
    def next(rest: List[Char]): String = rest match
      case '\\' :: 'n' :: more  => out.append('\n'); next(more)
      case '\\' :: '\\' :: more => out.append('\\'); next(more)
      case c :: more            => out.append(c); next(more)
      case Nil                  => out.toString
    next(line)
