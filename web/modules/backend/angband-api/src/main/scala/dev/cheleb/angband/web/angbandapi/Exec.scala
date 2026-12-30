package dev.cheleb.angband.web.angbandapi

import zio.*
import zio.json.*
import zio.stream.ZStream

import java.net.http.WebSocket
import java.nio.ByteBuffer
import java.nio.charset.StandardCharsets.UTF_8
import java.util.concurrent.{CompletableFuture, CompletionStage}
import scala.jdk.FutureConverters.*

/**
 * `angband.exec.v1` (api/exec.md): a command in an agent, over a WebSocket.
 * Every frame is binary; its first byte is the channel.
 */
object Exec:
  val protocol = "angband.exec.v1"

  object Channel:
    val stdin: Byte      = 0
    val stdout: Byte     = 1
    val stderr: Byte     = 2
    val resize: Byte     = 3
    val exit: Byte       = 4
    val closeStdin: Byte = 5

  /**
   * What a client may send.
   */
  val fromClient: Set[Byte] = Set(Channel.stdin, Channel.resize, Channel.closeStdin)

  /**
   * A frame from angband-api, its parts put together: its own are far smaller.
   */
  val maxFrame: Int = 1 << 20

  /**
   * Frames read from angband-api but not yet passed on. When they are, the
   * client stops reading: angband-api's writes wait, and so does the command.
   */
  val waiting: Int = 16

  /**
   * The `exit` frame of a command that couldn't run.
   */
  def exitWith(problem: Problem): Chunk[Byte] =
    Channel.exit +: Chunk.fromArray(ExitProblem(problem).toJson.getBytes(UTF_8))

  private final case class ExitProblem(problem: Problem) derives JsonEncoder

/**
 * What runs: the agent's harness, by the program its image names for it, or a
 * command.
 */
enum ExecWhat:
  case Harness
  case Command(words: List[String])

/**
 * What runs, and the terminal it runs in.
 */
final case class ExecRequest(what: ExecWhat, tty: Boolean, stdin: Boolean, cols: Option[Int], rows: Option[Int])

enum ExecEvent:
  /**
   * A frame of angband-api's, whole.
   */
  case Frame(bytes: Chunk[Byte])

  /**
   * angband-api closed: 1000 after `exit`, as the protocol says.
   */
  case Closed(status: Int, reason: String)

  /**
   * The connection broke, or angband-api broke the protocol.
   */
  case Broken(reason: Throwable)

/**
 * A command running in an agent, for as long as the scope it was opened in.
 */
trait ExecSession:

  /**
   * angband-api's frames, in order, then how it ended.
   */
  def events: ZStream[Any, Nothing, ExecEvent]

  /**
   * A frame to angband-api, once the previous one is sent.
   */
  def send(frame: Chunk[Byte]): Task[Unit]

/**
 * Asks the JDK for one more frame only once the previous one is in the queue: a
 * queue that is full stops the reading.
 */
private[angbandapi] final class ExecListener(events: Queue[ExecEvent], runtime: Runtime[Any])
    extends WebSocket.Listener:

  // The JDK calls one method at a time, for one socket.
  private val parts = java.io.ByteArrayOutputStream()

  override def onOpen(ws: WebSocket): Unit = ws.request(1)

  override def onBinary(ws: WebSocket, data: ByteBuffer, last: Boolean): CompletionStage[?] =
    val bytes = new Array[Byte](data.remaining)
    data.get(bytes)
    parts.write(bytes)
    if parts.size > Exec.maxFrame then
      ws.abort()
      offer(ExecEvent.Broken(RuntimeException(s"angband-api sent a frame of more than ${Exec.maxFrame} bytes")))
    else if !last then
      ws.request(1)
      null
    else
      val whole = Chunk.fromArray(parts.toByteArray)
      parts.reset()
      offer(ExecEvent.Frame(whole)).thenRun(() => ws.request(1))

  override def onText(ws: WebSocket, data: CharSequence, last: Boolean): CompletionStage[?] =
    ws.abort()
    offer(ExecEvent.Broken(RuntimeException(s"angband-api sent a text frame: that isn't ${Exec.protocol}")))

  override def onClose(ws: WebSocket, status: Int, reason: String): CompletionStage[?] =
    offer(ExecEvent.Closed(status, reason))

  override def onError(ws: WebSocket, error: Throwable): Unit =
    offer(ExecEvent.Broken(error)): Unit

  private def offer(event: ExecEvent): CompletableFuture[Unit] =
    Unsafe.unsafe(implicit unsafe => runtime.unsafe.runToFuture(events.offer(event).unit)).asJava.toCompletableFuture
