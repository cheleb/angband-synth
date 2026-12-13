package dev.cheleb.angband.web.app

import com.raquo.laminar.api.L.*
import dev.cheleb.angband.web.account.Account

/**
 * Who is signed in, for the pages. The session itself is a cookie that scripts
 * can't read: nothing here is a credential, and nothing is kept in the
 * browser's storage. Nobody can sign in until step 8c, which asks the server.
 */
object Session:

  val account: Signal[Option[Account]] = Val(None)
