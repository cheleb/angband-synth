package dev.cheleb.angband.web.angbandapi

import io.circe.Json
import io.circe.yaml.parser
import zio.test.*

/**
 * The check itself, one rule at a time: each case changes one thing in a
 * document, on the API's side unless it says otherwise.
 */
object ContractSpec extends ZIOSpecDefault:

  private val document =
    """openapi: 3.0.3
      |security: [{token: []}]
      |paths:
      |  /things/{id}:
      |    parameters: [{name: id, in: path, required: true, schema: {type: string}}]
      |    post:
      |      parameters: [{name: since, in: query, schema: {type: string}}]
      |      requestBody:
      |        required: true
      |        content: {application/json: {schema: {$ref: '#/components/schemas/Ask'}}}
      |      responses:
      |        '200': {content: {application/json: {schema: {$ref: '#/components/schemas/Thing'}}}}
      |        default: {content: {application/problem+json: {schema: {type: object}}}}
      |components:
      |  schemas:
      |    Ask:
      |      type: object
      |      required: [mode]
      |      properties: {mode: {type: string, enum: [slow, fast]}, note: {type: string}}
      |    Thing:
      |      type: object
      |      required: [size, state]
      |      properties:
      |        size: {type: integer}
      |        state: {type: string, enum: [up, down]}
      |        at: {type: string, format: date-time}
      |        parts: {type: array, items: {$ref: '#/components/schemas/Thing'}}
      |        labels: {type: object, additionalProperties: {type: string}}
      |""".stripMargin

  private def parse(yaml: String): Json = parser.parse(yaml).fold(throw _, identity)

  /**
   * What the check says, without the operation's name, when `from` becomes
   * `to`.
   */
  private def whenTheirs(from: String, to: String): List[String] = check(document, replace(from, to))
  private def whenOurs(from: String, to: String): List[String]   = check(replace(from, to), document)

  private def replace(from: String, to: String): String =
    require(document.contains(from), s"no such text in the document: $from")
    document.replace(from, to)

  private def check(ours: String, theirs: String): List[String] =
    Contract.problems(parse(ours), parse(theirs)).map(_.stripPrefix("POST /things/{id}: "))

  private def rule(name: String)(problems: => List[String])(expected: String*) =
    test(name)(assertTrue(problems == expected.toList))

  def spec = suite("the contract's check")(
    suite("accepts")(
      rule("the same document")(check(document, document))(),
      rule("another name for a path's parameter")(whenTheirs("{id}", "{thing}"))(),
      rule("a new operation")(whenTheirs("paths:\n", "paths:\n  /others: {get: {responses: {}}}\n"))(),
      rule("a new optional field sent")(
        whenTheirs("note: {type: string}}", "note: {type: string}, more: {type: string}}")
      )(),
      rule("a new field read")(
        whenTheirs("size: {type: integer}", "size: {type: integer}\n        color: {type: string}")
      )(),
      rule("a new optional parameter")(
        whenTheirs(
          "{name: since, in: query, schema: {type: string}}",
          "{name: since, in: query, schema: {type: string}}, {name: until, in: query, schema: {type: string}}"
        )
      )(),
      rule("a value more that it takes")(whenTheirs("[slow, fast]", "[slow, fast, idle]"))(),
      rule("a value less that it gives")(whenTheirs("[up, down]", "[up]"))(),
      rule("a reference with a description")(
        whenTheirs(
          "items: {$ref: '#/components/schemas/Thing'}",
          "items: {description: one, allOf: [{$ref: '#/components/schemas/Thing'}]}"
        )
      )(),
      rule("our reading any text")(whenOurs("type: string, enum: [up, down]", "type: string"))()
    ),
    suite("refuses")(
      rule("another method")(whenTheirs("    post:", "    put:"))("the API has no such method"),
      rule("another path")(whenTheirs("/things/", "/stuff/"))("the API has no such path"),
      rule("no token any more")(whenTheirs("security: [{token: []}]", "security: []"))("the API takes no token"),
      rule("our sending no token")(whenOurs("    post:", "    post:\n      security: []"))("the API requires a token"),
      rule("a parameter now required")(whenTheirs("in: query,", "in: query, required: true,"))(
        "the API requires the query parameter since"
      ),
      rule("a parameter renamed")(whenTheirs("name: since", "name: from"))(
        "the API doesn't know the query parameter since"
      ),
      rule("a new required field sent")(whenTheirs("required: [mode]", "required: [mode, note]"))(
        "request.note: the API requires it"
      ),
      rule("a field sent that it dropped")(whenTheirs(", note: {type: string}", ""))(
        "request.note: the API doesn't know it"
      ),
      rule("a value it no longer takes")(whenTheirs("[slow, fast]", "[slow]"))(
        "request.mode: the API doesn't take fast"
      ),
      rule("our sending any text")(whenOurs("type: string, enum: [slow, fast]", "type: string"))(
        "request.mode: we may send anything, the API takes only fast, slow"
      ),
      rule("no body any more")(whenTheirs("requestBody:", "x-was:"))("the API takes no body"),
      rule("a field read, now optional")(whenTheirs("required: [size, state]", "required: [state]"))(
        "answer 200.size: we need it, the API may leave it out"
      ),
      rule("a field read that it dropped")(whenTheirs("at: {type: string, format: date-time}", "when: {type: string}"))(
        "answer 200.at: the API doesn't know it"
      ),
      rule("another type")(whenTheirs("size: {type: integer}", "size: {type: string}"))(
        "answer 200.size: we have integer, the API string"
      ),
      rule("another type in a map")(
        whenTheirs("additionalProperties: {type: string}", "additionalProperties: {type: integer}")
      )(
        "answer 200.labels.*: we have string, the API integer"
      ),
      rule("another type in a list")(
        whenTheirs("items: {$ref: '#/components/schemas/Thing'}", "items: {type: string}")
      )(
        "answer 200.parts[]: we have object, the API string"
      ),
      rule("a format lost")(whenTheirs(", format: date-time", ""))(
        "answer 200.at: our format is date-time, the API's none"
      ),
      rule("a value we wouldn't read")(whenTheirs("[up, down]", "[up, down, broken]"))(
        "answer 200.state: we don't read broken"
      ),
      rule("a value that isn't text")(whenTheirs("[up, down]", "[up, down, 3]"))("answer 200.state: we don't read 3"),
      rule("an answer without a reader")(
        whenOurs("        default: {content: {application/problem+json: {schema: {type: object}}}}\n", "")
      )(
        "its answer default isn't handled"
      ),
      rule("a new status, read as an error")(
        whenTheirs(
          "        default:",
          "        '202': {content: {application/json: {schema: {type: object}}}}\n        default:"
        )
      )("answer 202: we use application/problem+json, the API application/json"),
      rule("a status it never gives")(whenOurs("        default:", "        '204': {}\n        default:"))(
        "the API never answers 204"
      ),
      rule("another kind of content")(
        whenTheirs("'200': {content: {application/json:", "'200': {content: {text/plain:")
      )(
        "answer 200: we use application/json, the API text/plain"
      ),
      rule("what it can't compare")(whenTheirs("size: {type: integer}", "size: {oneOf: [{type: integer}]}"))(
        "answer 200.size: this check doesn't know oneOf"
      )
    )
  )
