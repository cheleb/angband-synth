package dev.cheleb.angband.web

import dev.cheleb.angband.web.onboarding.CommandText
import zio.test.*

object CommandTextSpec extends ZIOSpecDefault:
  def spec = suite("a command, as text")(
    test("one argument on each line, as it is") {
      assertTrue(
        CommandText.read("orca\nrun\r\n\nimplement it, \"now\"\n{{.Task}}\n") ==
          List("orca", "run", "implement it, \"now\"", "{{.Task}}")
      )
    },
    test("whatever an argument holds comes back") {
      val command = List("sh", "-c", "a\nb", "\\n", "\\", "", "\\e", " x ", "\\d+")
      assertTrue(CommandText.read(CommandText.show(command)) == command)
    },
    test("a backslash before anything else stays")(assertTrue(CommandText.read("\\d+") == List("\\d+")))
  )
