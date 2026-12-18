package dev.cheleb.angband.web.angbandapi

import io.circe.Json

/**
 * Compares the OpenAPI document of our endpoints with angband-api's. It answers
 * one question: can what we send and what we read go wrong with an API that
 * follows its document?
 *
 *   - What we send must suit the API: every field it requires, none it doesn't
 *     know, no value it doesn't accept.
 *   - What we read must be promised by it: no field we need that it may leave
 *     out, no value we wouldn't understand, and an answer for every status.
 *
 * What we don't use isn't compared, so an addition to the API passes. Limits
 * (`pattern`, `minLength`, ...) aren't either: the API checks them. A schema
 * construct unknown here is a problem, never ignored.
 */
object Contract:

  private enum Direction:
    case Sent, Read

  def problems(ours: Json, theirs: Json): List[String] =
    for
      (path, item) <- fields(ours, "paths")
      (method, op) <- item.asObject.toList.flatMap(_.toList).filter((name, _) => methods(name))
      problem      <- fields(theirs, "paths").collectFirst { case (p, i) if shape(p) == shape(path) => i } match
                   case None            => List("the API has no such path")
                   case Some(theirItem) =>
                     theirItem.hcursor.downField(method).focus match
                       case None          => List("the API has no such method")
                       case Some(theirOp) => Comparison(ours, theirs).operation(op, theirOp, theirItem)
    yield s"${method.toUpperCase} $path: $problem"

  private val methods = Set("get", "put", "post", "delete", "patch", "head", "options")

  /**
   * The names of a path's parameters don't matter.
   */
  private def shape(path: String): String = path.replaceAll("\\{[^}]*}", "{}")

  private def fields(json: Json, name: String): List[(String, Json)] =
    json.hcursor.downField(name).focus.flatMap(_.asObject).fold(Nil)(_.toList)

  private def strings(json: Json, name: String): Set[String] =
    // Any kind of value: YAML reads `on` and `off` as booleans.
    json.hcursor
      .downField(name)
      .focus
      .flatMap(_.asArray)
      .fold(Nil)(_.toList)
      .map(v => v.asString.getOrElse(v.noSpaces))
      .toSet

  private final class Comparison(ours: Json, theirs: Json):

    def operation(op: Json, theirOp: Json, theirItem: Json): List[String] =
      security(op, theirOp) ++ parameters(op, theirOp, theirItem) ++ request(op, theirOp) ++ responses(op, theirOp)

    /**
     * Whether a token is needed. An operation's own `security` replaces the
     * document's; an empty one means none.
     */
    private def security(op: Json, theirOp: Json): List[String] =
      (secured(ours, op), secured(theirs, theirOp)) match
        case (false, true) => List("the API requires a token")
        case (true, false) => List("the API takes no token")
        case _             => Nil

    private def secured(document: Json, op: Json): Boolean =
      op.hcursor
        .downField("security")
        .focus
        .orElse(document.hcursor.downField("security").focus)
        .flatMap(_.asArray)
        .exists(_.nonEmpty)

    private def parameters(op: Json, theirOp: Json, theirItem: Json): List[String] =
      val sent  = list(ours, op, "parameters").filterNot(in(_) == "path")
      val known =
        (list(theirs, theirOp, "parameters") ++ list(theirs, theirItem, "parameters")).filterNot(in(_) == "path")
      val missing = known.filter(required).filterNot(p => sent.exists(s => key(s) == key(p) && required(s)))
      val unknown = sent.filterNot(s => known.exists(key(_) == key(s)))
      missing.map(p => s"the API requires the ${key(p)}") ++
        unknown.map(s => s"the API doesn't know the ${key(s)}") ++
        sent.flatMap(s =>
          known.find(key(_) == key(s)).toList.flatMap(p => schema(of(s), of(p), key(s), Direction.Sent, Set.empty))
        )

    private def list(document: Json, json: Json, name: String): List[Json] =
      json.hcursor.downField(name).focus.flatMap(_.asArray).fold(Nil)(_.toList).map(resolve(document, _))

    private def in(parameter: Json): String  = parameter.hcursor.get[String]("in").getOrElse("")
    private def key(parameter: Json): String =
      // Header names ignore case.
      val name = parameter.hcursor.get[String]("name").getOrElse("")
      s"${in(parameter)} parameter ${if in(parameter) == "header" then name.toLowerCase else name}"
    private def required(json: Json): Boolean = json.hcursor.get[Boolean]("required").getOrElse(false)
    private def of(json: Json): Json          = json.hcursor.downField("schema").focus.getOrElse(Json.obj())

    private def request(op: Json, theirOp: Json): List[String] =
      val sent  = op.hcursor.downField("requestBody").focus.map(resolve(ours, _))
      val known = theirOp.hcursor.downField("requestBody").focus.map(resolve(theirs, _))
      (sent, known) match
        case (None, Some(body)) if required(body)                    => List("the API requires a body")
        case (Some(_), None)                                         => List("the API takes no body")
        case (Some(body), Some(b)) if required(b) && !required(body) =>
          List("the API requires a body, ours is optional")
        case (Some(body), Some(b)) => content(body, b, "request", Direction.Sent)
        case _                     => Nil

    /**
     * Every answer the API declares must have one of ours that reads it: the
     * same status, or our `default`. A status only we declare reads nothing.
     */
    private def responses(op: Json, theirOp: Json): List[String] =
      val read     = fields(op, "responses").map((status, r) => status -> resolve(ours, r)).toMap
      val declared = fields(theirOp, "responses").map((status, r) => status -> resolve(theirs, r))
      val unknown  = read.keySet -- declared.map(_._1) - "default"
      unknown.toList.sorted.map(status => s"the API never answers $status") ++
        declared.flatMap { (status, response) =>
          read.get(status).orElse(read.get("default")) match
            case None      => List(s"its answer $status isn't handled")
            case Some(our) => content(our, response, s"answer $status", Direction.Read)
        }

    private def content(our: Json, their: Json, where: String, direction: Direction): List[String] =
      val (mine, known) = (fields(our, "content").toMap, fields(their, "content").toMap)
      if mine.isEmpty && known.isEmpty then Nil
      else if mine.isEmpty && direction == Direction.Read then Nil // we ignore its body
      else
        mine.keySet.intersect(known.keySet).toList match
          case Nil    => List(s"$where: we use ${names(mine.keySet)}, the API ${names(known.keySet)}")
          case shared => shared.flatMap(t => schema(of(mine(t)), of(known(t)), where, direction, Set.empty))

    private def names(values: Set[String]): String =
      if values.isEmpty then "nothing" else values.toList.sorted.mkString(", ")

    private def schema(
      our: Json,
      their: Json,
      at: String,
      direction: Direction,
      seen: Set[(String, String)]
    ): List[String] =
      val refs = (ref(our).getOrElse(""), ref(their).getOrElse(""))
      if refs._1.nonEmpty && refs._2.nonEmpty && seen(refs) then Nil // a recursive type
      else compare(resolve(ours, our), resolve(theirs, their), at, direction, seen + refs)

    private def compare(
      our: Json,
      their: Json,
      at: String,
      direction: Direction,
      seen: Set[(String, String)]
    ): List[String] =
      val unsupported =
        List("allOf", "oneOf", "anyOf", "not", "nullable").filter(k =>
          our.hcursor.downField(k).succeeded || their.hcursor.downField(k).succeeded
        )
      val (type1, type2) = (kind(our), kind(their))
      if unsupported.nonEmpty then List(s"$at: this check doesn't know ${unsupported.mkString(", ")}")
      else if type1 != type2 then List(s"$at: we have $type1, the API $type2")
      else
        type1 match
          case "object" => obj(our, their, at, direction, seen)
          case "array"  =>
            schema(child(our, "items"), child(their, "items"), s"$at[]", direction, seen)
          case _ => values(our, their, at, direction)

    private def kind(json: Json): String              = json.hcursor.get[String]("type").getOrElse("no type")
    private def child(json: Json, name: String): Json = json.hcursor.downField(name).focus.getOrElse(Json.obj())

    private def obj(
      our: Json,
      their: Json,
      at: String,
      direction: Direction,
      seen: Set[(String, String)]
    ): List[String] =
      val (mine, known)      = (fields(our, "properties").toMap, fields(their, "properties").toMap)
      val (always, promised) = (strings(our, "required"), strings(their, "required"))
      val presence           = direction match
        case Direction.Sent => (promised -- always).toList.sorted.map(f => s"$at.$f: the API requires it")
        case Direction.Read =>
          (always -- promised)
            .intersect(known.keySet)
            .toList
            .sorted
            .map(f => s"$at.$f: we need it, the API may leave it out")
      val unknown = (mine.keySet -- known.keySet).toList.sorted.map(f => s"$at.$f: the API doesn't know it")
      val common  = mine.keySet.intersect(known.keySet).toList.sorted
      val map     = (entries(our), entries(their)) match
        case (Some(a), Some(b))                               => schema(a, b, s"$at.*", direction, seen)
        case (Some(_), None)                                  => List(s"$at: we have a map, the API a fixed object")
        case (None, Some(_)) if mine.isEmpty || known.isEmpty => List(s"$at: the API has a map")
        case _                                                => Nil
      presence ++ unknown ++ common.flatMap(f => schema(mine(f), known(f), s"$at.$f", direction, seen)) ++ map

    private def entries(json: Json): Option[Json] =
      json.hcursor.downField("additionalProperties").focus.filter(_.isObject)

    /**
     * The receiving side must accept every value the other may give. One that
     * takes any text, or any number, does.
     */
    private def values(our: Json, their: Json, at: String, direction: Direction): List[String] =
      val (mine, known) = (strings(our, "enum"), strings(their, "enum"))
      val enums         = direction match
        case Direction.Sent if known.nonEmpty =>
          if mine.isEmpty then List(s"$at: we may send anything, the API takes only ${names(known)}")
          else Option.when(!mine.subsetOf(known))(s"$at: the API doesn't take ${names(mine -- known)}").toList
        case Direction.Read if mine.nonEmpty =>
          if known.isEmpty then List(s"$at: the API may answer anything, we read only ${names(mine)}")
          else Option.when(!known.subsetOf(mine))(s"$at: we don't read ${names(known -- mine)}").toList
        case _ => Nil
      val (f1, f2) = (format(our), format(their))
      val formats  = (direction, f1, f2) match
        case (_, a, b) if a == b                                => Nil
        case (Direction.Read, None, _)                          => Nil // we keep it as it is
        case (_, Some("int32"), None) if kind(our) == "integer" => Nil // the API's plain integers are small
        case (_, None, Some("int32")) if kind(our) == "integer" => Nil
        case (Direction.Sent, Some(_), None)                    => Nil // a date is a text too
        case (Direction.Sent, Some("int32"), Some("int64"))     => Nil
        case (_, a, b)                                          => List(s"$at: our format is ${a.getOrElse("none")}, the API's ${b.getOrElse("none")}")
      enums ++ formats

    private def format(json: Json): Option[String] = json.hcursor.get[String]("format").toOption

    /**
     * A reference with a description next to it is written as an `allOf` of
     * one.
     */
    private def ref(json: Json): Option[String] =
      json.hcursor.get[String]("$ref").toOption.orElse(alone(json).flatMap(ref))

    private def alone(json: Json): Option[Json] =
      json.hcursor.get[List[Json]]("allOf").toOption.collect { case List(one) => one }

    private def resolve(document: Json, json: Json): Json =
      ref(json) match
        case None       => alone(json).fold(json)(resolve(document, _))
        case Some(path) =>
          val target = path
            .stripPrefix("#/")
            .split('/')
            .foldLeft(Option(document))((j, k) => j.flatMap(_.hcursor.downField(k).focus))
          resolve(document, target.getOrElse(sys.error(s"no $path in the document")))
