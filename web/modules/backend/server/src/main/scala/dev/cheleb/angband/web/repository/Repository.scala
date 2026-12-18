package dev.cheleb.angband.web.repository

import com.zaxxer.hikari.HikariConfig
import com.zaxxer.hikari.HikariDataSource
import dev.cheleb.angband.web.config.DatabaseConfig
import zio.*

import javax.sql.DataSource

/**
 * Pooled DataSource, closed when the server scope ends.
 */
val dataSource: RLayer[DatabaseConfig, DataSource] =
  ZLayer.scoped {
    for
      config     <- ZIO.service[DatabaseConfig]
      dataSource <- ZIO.fromAutoCloseable(ZIO.attempt {
                      val hikari = HikariConfig()
                      hikari.setJdbcUrl(config.url)
                      hikari.setUsername(config.user)
                      hikari.setPassword(config.password)
                      hikari.setMaximumPoolSize(config.maximumPoolSize)
                      HikariDataSource(hikari)
                    })
    yield dataSource
  }
