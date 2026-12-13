package com.example.maironconsole.app.three

import THREE.*
import com.raquo.laminar.api.L.*

/**
 * Minimal Three.js scene rendered into a Laminar element.
 */
object SpinningCube:

  def apply(width: Int = 400, height: Int = 300): HtmlElement =
    val scene  = new Scene()
    val camera = new PerspectiveCamera(70, width.toDouble / height, 0.1, 100)
    camera.position.set(0, 0, 3)

    val cube = new Mesh(new BoxGeometry(1, 1, 1), MeshNormalMaterial())
    scene.add(cube)

    val renderer = WebGLRenderer(antialias = true, alpha = true)
    renderer.setSize(width, height)

    div(
      cls := "panel",
      h2("Three.js"),
      onMountUnmountCallback(
        mount = ctx =>
          ctx.thisNode.ref.appendChild(renderer.domElement)
          renderer.setAnimationLoop { () =>
            cube.rotation.x += 0.01
            cube.rotation.y += 0.01
            renderer.render(scene, camera)
          }
        ,
        unmount = _ => renderer.setAnimationLoop(null)
      )
    )
