package com.example.maironconsole.backend.magnum

import com.augustnagro.magnum.*

import java.util.UUID

/**
 * Mix into a companion object to get a DbCodec for an opaque UUID id type.
 */
trait UUIDMapper[A](a2id: A => UUID, id2a: UUID => A):
  given DbCodec[A] = DbCodec.UUIDCodec.biMap[A](id2a, a2id)
