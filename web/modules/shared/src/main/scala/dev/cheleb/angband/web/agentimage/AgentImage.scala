package dev.cheleb.angband.web.agentimage

import sttp.tapir.Schema
import zio.json.JsonCodec

import java.time.OffsetDateTime

/**
 * An image agents may run, as an admin sees it (plans/agent-image-list.md).
 * `name` is what the calls take, `image` its full name. `state` is
 * angband-api's word (`ready`, `inspecting`, `refused`), kept as text.
 * `harnesses`: what its last inspection found in it. `managed`: added through
 * Angband, which may remove it once `profiles`, whose agents run it, is empty.
 */
final case class AgentImage(
  name: String,
  image: String,
  managed: Boolean,
  state: String,
  detail: Option[String] = None,
  contract: Option[Int] = None,
  harnesses: List[String] = Nil,
  digest: Option[String] = None,
  inspectedAt: Option[OffsetDateTime] = None,
  profiles: List[String] = Nil
) derives JsonCodec,
      Schema

/**
 * An image profiles name that isn't in the list.
 */
final case class UnlistedImage(image: String, profiles: List[String]) derives JsonCodec, Schema

/**
 * `enforced`: agents start on these images only, each `ready` and with the
 * profile's harness.
 */
final case class AgentImages(images: List[AgentImage], unlisted: List[UnlistedImage], enforced: Boolean)
    derives JsonCodec,
      Schema:

  /** Those a profile of this harness may name. */
  def choices(harness: String): List[AgentImage] = images.filter(problem(_, harness).isEmpty)

  /**
   * Why a profile of this harness can't run the image, however its name is
   * written; None when it can.
   */
  def refusal(image: String, harness: String): Option[String] =
    val full = AgentImage.fullName(image)
    images.find(_.image == full).fold(Some("it isn't in the list"))(problem(_, harness))

  private def problem(i: AgentImage, harness: String): Option[String] =
    if i.state == "inspecting" then Some("it's still being inspected")
    else if i.state != "ready" then Some(s"it was ${i.state}" + i.detail.fold("")(d => s": $d"))
    else if !i.harnesses.contains(harness) then Some(s"it doesn't have the harness $harness")
    else None

/**
 * The image an admin adds, by the name `docker pull` takes.
 */
final case class NewAgentImage(image: String) derives JsonCodec, Schema

object AgentImage:

  /**
   * angband-api's own limit: it says what is wrong with a name.
   */
  val maxLength = 512

  /**
   * The names the list's paths take.
   */
  val name = "^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$".r

  /**
   * As Kubernetes reads an image's name, and angband-api (`FullImage`,
   * internal/agent/images.go): `agent:dev` is `docker.io/library/agent:dev`,
   * and one with neither tag nor digest is its latest. Only to compare: a name
   * that isn't one is angband-api's to refuse.
   */
  def fullName(image: String): String =
    val trimmed        = image.trim
    val (path, digest) = trimmed.span(_ != '@')
    val named          = path.lastIndexOf(':') > path.lastIndexOf('/')
    val first          = path.takeWhile(_ != '/')
    val hosted         = path.contains('/') && (first.exists(c => c == '.' || c == ':') || first == "localhost")
    val host           = if !hosted then "docker.io" else if first == "index.docker.io" then "docker.io" else first
    val rest           = if hosted then path.drop(first.length + 1) else path
    val library        = if host == "docker.io" && !rest.contains('/') then "library/" else ""
    val tag            = if named || digest.nonEmpty then "" else ":latest"
    s"$host/$library$rest$tag$digest"
