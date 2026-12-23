package dev.cheleb.angband.web.domain.session

import zio.*

/**
 * Keeps sessions, and logins in progress, until they expire
 * (plans/phase-8-api-and-web.md, decision 28). In memory for now.
 *
 * For an implementation outside this process: a session holds a user's token,
 * so encrypt it first. `SessionStoreContract`, in the server's tests, says what
 * every implementation does.
 */
trait SessionStore[A]:
  def put(key: String, value: A, lasts: Duration): Task[Unit]
  def get(key: String): Task[Option[A]]

  /**
   * Gets it and deletes it, at once: of two callers, one has it.
   */
  def take(key: String): Task[Option[A]]

/**
 * In this process: a restart forgets everything. Past `limit` entries, the one
 * closest to its end makes room, as anyone can start a login.
 */
final class InMemorySessionStore[A] private (
  entries: Ref[Map[String, InMemorySessionStore.Entry[A]]],
  limit: Int
) extends SessionStore[A]:

  override def put(key: String, value: A, lasts: Duration): UIO[Unit] =
    Clock.instant.flatMap { now =>
      entries.update { all =>
        val alive = all.filter((_, entry) => entry.expires.isAfter(now)) - key
        val room  = if alive.size < limit then alive else alive - alive.minBy((_, entry) => entry.expires)._1
        room.updated(key, InMemorySessionStore.Entry(value, now.plus(lasts)))
      }
    }

  override def get(key: String): UIO[Option[A]] = entries.get.flatMap(alive(_, key))

  override def take(key: String): UIO[Option[A]] =
    entries.getAndUpdate(_ - key).flatMap(alive(_, key))

  private def alive(all: Map[String, InMemorySessionStore.Entry[A]], key: String): UIO[Option[A]] =
    Clock.instant.map(now => all.get(key).filter(_.expires.isAfter(now)).map(_.value))

object InMemorySessionStore:
  private final case class Entry[A](value: A, expires: java.time.Instant)

  def make[A](limit: Int = 10_000): UIO[SessionStore[A]] =
    Ref.make(Map.empty[String, Entry[A]]).map(InMemorySessionStore(_, limit))

  def layer[A: Tag]: ULayer[SessionStore[A]] = ZLayer(make[A]())
