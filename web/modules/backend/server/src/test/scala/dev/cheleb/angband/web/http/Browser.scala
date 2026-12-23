package dev.cheleb.angband.web.http

import dev.cheleb.angband.web.fake.FakeAngbandApi
import zio.*
import zio.http.*
import zio.json.*
import zio.stream.*

/**
 * A browser on our pages: it keeps the cookies, and says where its requests
 * come from.
 */
final class Browser private (app: Routes[Any, Response], jar: Ref[Map[String, String]]):

  import Browser.*

  def get(path: String): Task[Answer] = send(Request.get(url(path)))

  def post(path: String, body: String = "", origin: Option[String] = Some(Browser.origin)): Task[Answer] =
    change(Method.POST, path, body, origin)

  def put(path: String, body: String, origin: Option[String] = Some(Browser.origin)): Task[Answer] =
    change(Method.PUT, path, body, origin)

  def delete(path: String): Task[Answer] = change(Method.DELETE, path, "", Some(Browser.origin))

  private def change(method: Method, path: String, body: String, origin: Option[String]): Task[Answer] =
    val request =
      Request(method = method, url = url(path), body = Body.fromString(body))
        .addHeader("Content-Type", "application/json")
    send(origin.fold(request)(request.addHeader("Origin", _)))

  /**
   * An `EventSource`: its events, as text. It ends when the server ends it, or
   * the scope does.
   */
  def follow(path: String, lastEventId: Option[String] = None): ZIO[Scope, Throwable, ZStream[Any, Throwable, String]] =
    for
      kept     <- jar.get
      cookie    = kept.map((name, value) => s"$name=$value").mkString("; ")
      request   = Request.get(url(path)).addHeader("Cookie", cookie)
      response <- app.runZIO(lastEventId.fold(request)(request.addHeader("Last-Event-ID", _)))
      _        <- ZIO.unless(response.status.code == 200)(ZIO.fail(RuntimeException(s"following: ${response.status}")))
    yield response.body.asStream.via(ZPipeline.utf8Decode >>> ZPipeline.splitOn("\n\n"))

  def cookies: UIO[Map[String, String]] = jar.get

  /**
   * Presses the button, says yes on GitHub's page as `who`, and comes back.
   */
  def logIn(fake: FakeAngbandApi, who: FakeAngbandApi.Account, joining: Option[String] = None): Task[Answer] =
    start(joining).flatMap((state, challenge) => fake.approve(who, state, challenge)).flatMap(back)

  /**
   * The state and the challenge GitHub's page is given.
   */
  def start(joining: Option[String] = None): Task[(String, String)] =
    for
      answer <- post("/api/login", joining.fold("{}")(message => s"""{"joining":{"message":${message.toJson}}}"""))
      page   <- ZIO
                .fromEither(answer.body.fromJson[Map[String, String]])
                .mapError(_ => RuntimeException(s"login: $answer"))
                .flatMap(started => ZIO.fromEither(URL.decode(started("url"))))
      one = (name: String) => page.queryParams.getAll(name).head
    yield (one("state"), one("code_challenge"))

  def back(address: String): Task[Answer] = get(address.stripPrefix(Browser.origin))

  private def url(path: String) = URL.decode(path).fold(throw _, identity)

  private def send(request: Request): Task[Answer] =
    for
      kept     <- jar.get
      cookie    = kept.map((name, value) => s"$name=$value").mkString("; ")
      response <- ZIO.scoped(app.runZIO(if kept.isEmpty then request else request.addHeader("Cookie", cookie)))
      body     <- response.body.asString
      set       = response.headers.filter(_.headerName.equalsIgnoreCase("set-cookie")).map(_.renderedValue).toList
      _        <- jar.update(set.foldLeft(_)(keep))
    yield Answer(
      response.status.code,
      body,
      response.rawHeader("location"),
      set,
      response.headers.map(h => h.headerName.toLowerCase -> h.renderedValue).toMap
    )

  private def keep(jar: Map[String, String], set: String): Map[String, String] =
    val (name, value) = set.takeWhile(_ != ';').span(_ != '=')
    if set.contains("Max-Age=0") then jar - name else jar.updated(name, value.drop(1))

object Browser:
  val origin = "https://web.test"

  final case class Answer(
    status: Int,
    body: String,
    location: Option[String],
    cookies: List[String],
    headers: Map[String, String]
  )

  def open(app: Routes[Any, Response]): UIO[Browser] = Ref.make(Map.empty[String, String]).map(Browser(app, _))
