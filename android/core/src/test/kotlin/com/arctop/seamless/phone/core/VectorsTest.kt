package com.arctop.seamless.phone.core

import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** This client against the server's vectors, as their README asks: every file, every case. */
class VectorsTest {
    private class Read<T>(val name: String, val value: T, val case: Json.Obj)

    private fun <T> readAll(file: String, read: (ByteArray) -> T): List<Read<T>> =
        Vectors.cases(file).map { case ->
            val name = case.text("name")
            val bytes = case.bytes("bytes")
            assertEquals("$name: the hash of its bytes", case.text("hash"), Hash.of(bytes).text)
            assertEquals("$name: what its bytes say", case.at("reads"), Json.parse(bytes))
            Read(name, read(bytes), case)
        }.also { all -> assertEquals("$file: two cases of one name", all.size, all.map { it.name }.toSet().size) }

    private val items by lazy { readAll("items.json", Item::read) }
    private val facts by lazy { readAll("facts.json", Facts::read) }
    private val entries by lazy { readAll("entries.json", Entry::read) }

    @Test
    fun everyFileOfTheFolderIsRead() {
        val there = Vectors.folder.list { _, name -> name.endsWith(".json") }.orEmpty().toSet()
        assertEquals("the vector files", Vectors.FILES, there)
        Vectors.FILES.forEach { assertTrue(it, Vectors.file(it).members.size > 1) }
    }

    @Test
    fun keysHaveTheirFingerprints() {
        val file = Vectors.file("keys.json")
        val transport = PublicKey.ofSpki(file.at("transport").bytes("public_key"))
        val approver = PublicKey.ofPoint(file.at("approver").bytes("public_key"))
        assertEquals(file.at("transport").text("fingerprint"), transport.transportFingerprint.text)
        assertEquals(file.at("approver").text("fingerprint"), approver.approverFingerprint.text)
        assertArrayEquals(approver.point, PublicKey.ofSpki(approver.spki).point)
        assertEquals(file.at("certificate").text("leaf"), Leaf.of(file.at("certificate").bytes("der")).text)
    }

    /**
     * What a phone is handed to find its server names the leaf to hold it to. The rest of that text is an address, which
     * the app takes apart, and its own test reads every line of the file (PairingTextTest).
     */
    @Test
    fun thePairingTextsNameTheServersLeaf() {
        val file = Vectors.file("pairing.json")
        val leaf = Leaf.parse(Vectors.file("keys.json").at("certificate").text("leaf"))
        for (line in Vectors.cases(file, "reads")) {
            assertEquals(line.text("name"), leaf, Leaf.parse(line.text("leaf")))
            assertTrue(line.text("name"), line.text("text").trim().endsWith("&leaf=$leaf"))
        }
        assertTrue(Vectors.cases(file, "refuse").all { it.text("why").isNotEmpty() })
    }

    @Test
    fun itemsReadFromTheirBytes() {
        for (item in items) assertEquals(item.name, item.case.at("reads"), item.value.toJson())
        assertEquals("one of every kind", Decisions.rows.map { it.kind }.toSet(), items.map { it.value.kind }.toSet())
        for (item in items) {
            for (offered in item.value.decisions) {
                assertNotNull("${item.name}: ${offered.name} has a row", Decisions.row(item.value.kind, offered.name))
            }
        }
    }

    @Test
    fun factsReadFromTheirBytesAndAreOfTheirItem() {
        for (one in facts) {
            assertEquals(one.name, one.case.at("reads"), one.value.toJson())
            val item = items.single { it.name == one.case.text("item") }
            assertTrue("${one.name}: of its item", one.value.areOf(item.value))
            val others = items.filter { it.value.id != item.value.id }
            assertFalse("${one.name}: of no other", others.any { one.value.areOf(it.value) })
        }
        val kinds = facts.map { it.value.kind }.toSet()
        assertEquals("every kind of request", setOf("request", "refresh", "grant", "move"), kinds)
        assertTrue("a request with a choice", facts.any { it.value.accessChoices.isNotEmpty() })
        assertTrue("a request that carries something", facts.any { it.value.carry != null })
        assertTrue("a request that carries nothing", facts.any { it.value.carry == null })
    }

    @Test
    fun entriesReadFromTheirBytes() {
        for (entry in entries) assertEquals(entry.name, entry.case.at("reads"), entry.value.toJson())
    }

    @Test
    fun digestsAreComputed() {
        val file = Vectors.file("digests.json")
        for (sum in Vectors.cases(file, "sums")) {
            assertEquals(sum.text("name"), sum.text("hash"), Hash.sum(sum.texts("members")).text)
        }
        for (batch in Vectors.cases(file, "batches")) {
            val tasks = batch.at("items").list().map { it.text("id") to Hash.parse(it.text("hash")) }
            assertEquals(batch.text("name"), batch.text("bytes"), Hash.batchBytes(tasks))
            assertEquals(batch.text("name"), batch.text("hash"), Hash.batch(tasks).text)
        }
    }

    @Test
    fun theTableIsTheServers() {
        val file = Vectors.file("decisions.json")
        val phones = mapOf("signs" to Decisions.Phone.SIGNS, "page" to Decisions.Phone.PAGE)
        val kinds = mapOf("text" to Decisions.Kind.TEXT, "list" to Decisions.Kind.LIST)
        val from = mapOf("phone" to Decisions.From.PHONE, "answer" to Decisions.From.ANSWER)
        val theirs = Vectors.cases(file, "decisions").map { row ->
            assertEquals(setOf("kind", "decision", "phone", "params", "bind"), row.members.keys)
            Decisions.Row(
                kind = row.text("kind"),
                decision = row.text("decision"),
                phone = phones.getValue(row.text("phone")),
                params = row.at("params").list().map {
                    Decisions.Param(it.text("name"), kinds.getValue(it.text("form")))
                },
                bind = row.at("bind").list().map {
                    assertEquals("what is bound is text", "text", it.text("form"))
                    Decisions.Bind(it.text("name"), from.getValue(it.text("from")))
                },
            )
        }
        assertEquals(theirs, Decisions.rows)
        assertEquals(file.at("approvals_max"), Json.Num(Decisions.APPROVALS_MAX.toString()))
        assertEquals(file.at("entries_max"), Json.Num(Decisions.ENTRIES_MAX.toString()))
    }

    /** One case of messages.json, with what its group says of it. */
    private class Signed(val tag: String, val key: String, val case: Json.Obj) {
        val name = "$tag: ${case.text("name")}"
        val members = case.at("members")
        val message = case.bytes("message")
    }

    private fun signed(group: String): List<Signed> {
        val of = Vectors.file("messages.json").at(group) as Json.Obj
        return Vectors.cases(of, "cases").map { Signed(of.text("tag"), of.text("key"), it) }
    }

    private val transport by lazy { PublicKey.ofSpki(Vectors.file("keys.json").at("transport").bytes("public_key")) }
    private val approver by lazy { PublicKey.ofPoint(Vectors.file("keys.json").at("approver").bytes("public_key")) }

    @Test
    fun everyMessageIsEncodedAndEverySignatureVerifies() {
        val groups = listOf("pairing", "session", "decision", "unlock")
        assertEquals("the four messages", groups.toSet() + "about", Vectors.file("messages.json").members.keys)
        var last = "no message".toByteArray()
        for (case in groups.flatMap(::signed)) {
            val body = canonical(case.members)
            assertEquals("${case.name}: its body", case.case.text("body"), body)
            val message = case.tag.toByteArray() + 0 + body.toByteArray()
            assertArrayEquals("${case.name}: its message", message, case.message)

            val key = mapOf("transport" to transport, "approver" to approver).getValue(case.key)
            val signature = case.case.bytes("signature")
            assertTrue("${case.name}: its signature", key.verifies(case.message, signature))
            assertFalse("${case.name}: over another message", key.verifies(last, signature))
            if (case.tag == "seamless phone pairing v1") {
                val second = case.case.bytes("transport_signature")
                assertTrue("${case.name}: the transport key's too", transport.verifies(case.message, second))
                assertFalse("${case.name}: the other key's", approver.verifies(case.message, second))
            }
            last = case.message
        }
    }

    @Test
    fun theThreeMessagesWithoutAnItemAreBuiltFromTheirParts() {
        for (case in signed("pairing")) {
            val built = PairingMessage(
                transportKey = PublicKey.ofSpki(case.members.bytes("transport_key")),
                approverKey = PublicKey.ofPoint(case.members.bytes("approver_key")),
                leaf = Leaf.parse(case.members.text("leaf")),
                name = case.members.text("name"),
            )
            assertArrayEquals(case.name, case.message, built.bytes())
            assertArrayEquals(case.name, case.message, built.signing().message())
        }
        for (case in signed("session")) {
            val built = SessionMessage(
                device = case.members.text("device"),
                ticket = case.members.text("ticket"),
                challenge = case.members.bytes("challenge"),
                leaf = Leaf.parse(case.members.text("leaf")),
            )
            assertArrayEquals(case.name, case.message, built.bytes())
        }
        for (case in signed("unlock")) {
            val built = UnlockMessage(
                device = case.members.text("device"),
                credential = case.members.text("credential"),
                project = case.members.text("project"),
                unlock = case.members.text("unlock"),
                challenge = case.members.bytes("challenge"),
            )
            assertArrayEquals(case.name, case.message, built.bytes())
            assertArrayEquals(case.name, case.message, built.signing().message())
        }
    }

    /**
     * Every decision is built again from what a screen showed, and its message is the vector's to the byte. A row
     * this phone signs has a message, and no other row has one.
     */
    @Test
    fun everyDecisionIsBuiltFromWhatWasShown() {
        val seen = mutableSetOf<Pair<String, String>>()
        for (case in signed("decision")) {
            val shown = case.members.at("items").list().map { wanted ->
                items.map { it.value }.single { it.id == wanted.text("id") && it.hash.text == wanted.text("hash") }
            }
            val decision = case.members.text("decision")
            val params = (case.members.at("params") as Json.Obj).members
            val bind = (case.members.at("bind") as Json.Obj).members.mapValues { it.value.text() }
            val choice = Choice(
                items = shown,
                decision = decision,
                params = params,
                facts = facts.map { it.value }.find { it.areOf(shown.first()) },
                entries = entries.map { it.value },
            )
            fun sign(bind: Map<String, String>): ByteArray = choice.message(
                Ticket(case.members.text("ticket"), case.members.bytes("challenge"), bind),
                device = case.members.text("device"),
                credential = case.members.text("credential"),
            )
            assertArrayEquals(case.name, case.message, sign(bind))
            seen += shown.first().kind to decision
            // What the approver key is handed is that message and no other, under words with nothing hidden in them.
            val handed = choice.signing(
                Ticket(case.members.text("ticket"), case.members.bytes("challenge"), bind),
                device = case.members.text("device"),
                credential = case.members.text("credential"),
            )
            assertArrayEquals(case.name, case.message, handed.message())
            assertTrue(case.name, handed.title.isNotEmpty() && (handed.title + handed.text).codePoints().noneMatch(::hides))

            // An answer that says otherwise about anything the phone knows, or leaves it out, is not signed.
            val row = checkNotNull(Decisions.row(shown.first().kind, decision))
            for (one in row.bind) {
                val without = refused("${case.name}: without ${one.name}") { sign(bind - one.name) }
                assertEquals(case.name, Fault.ANSWER, without.fault)
                if (one.from == Decisions.From.ANSWER) continue
                val other = refused("${case.name}: another ${one.name}") { sign(bind + (one.name to "another")) }
                assertEquals(case.name, Fault.ANSWER, other.fault)
            }
            val more = refused("${case.name}: one member more") { sign(bind + ("more" to "")) }
            assertEquals(case.name, Fault.ANSWER, more.fault)
        }
        val signs = Decisions.rows.filter { it.phone == Decisions.Phone.SIGNS }.map { it.kind to it.decision }
        assertEquals("a message for every row this phone signs", signs.toSet(), seen)
    }

    /** Each fault, by the reason it must be refused for: a parser that trips over another one proves nothing. */
    private val reasons = mapOf(
        "duplicate-member" to Fault.DUPLICATE,
        "duplicate-member-escaped" to Fault.DUPLICATE,
        "invalid-utf8" to Fault.UTF8,
        "overlong-utf8" to Fault.UTF8,
        "surrogate-in-utf8" to Fault.UTF8,
        "lone-high-surrogate" to Fault.SURROGATE,
        "lone-low-surrogate" to Fault.SURROGATE,
        "trailing-bytes" to Fault.SYNTAX,
        "second-object" to Fault.SYNTAX,
        "byte-order-mark" to Fault.SYNTAX,
        "truncated" to Fault.SYNTAX,
        "raw-control-character" to Fault.SYNTAX,
        "trailing-comma" to Fault.SYNTAX,
        "comment" to Fault.SYNTAX,
        "unquoted-name" to Fault.SYNTAX,
        "number-for-a-string" to Fault.TYPE,
        "boolean-for-a-string" to Fault.TYPE,
        "null-for-a-string" to Fault.TYPE,
        "string-for-a-boolean" to Fault.TYPE,
        "member-missing" to Fault.MISSING_MEMBER,
        "member-unknown" to Fault.UNKNOWN_MEMBER,
        "version-unknown" to Fault.VERSION,
    )

    @Test
    fun everyFaultIsRefusedForItsOwnReason() {
        val readers = mapOf<String, (ByteArray) -> Any>(
            "item" to Item::read,
            "facts" to Facts::read,
            "entry" to Entry::read,
        )
        val seen = mutableSetOf<String>()
        for (case in Vectors.cases("refuse.json")) {
            val name = "${case.text("reads")} ${case.text("name")}"
            val refusal = refused(name) { readers.getValue(case.text("reads"))(case.bytes("bytes")) }
            assertEquals("$name (${refusal.message})", reasons[case.text("name")], refusal.fault)
            seen += case.text("name")
        }
        assertEquals("every reason has a case", reasons.keys, seen)
    }
}

/** The typed form written out again, to hold every field of it to what the vector reads. */
private fun Item.toJson(): Json = obj(
    "v" to Json.Num("1"),
    "id" to str(id),
    "kind" to str(kind),
    "thing" to str(thing),
    "project" to str(project),
    "since" to str(since),
    "title" to str(title),
    "mark" to str(mark),
    "blocks" to Json.Bool(blocks),
    "asker" to obj(
        "session" to str(asker.session),
        "name" to str(asker.name),
        "account" to str(asker.account),
        "program" to str(asker.program),
    ),
    "question" to (question?.toJson() ?: obj()),
    "evidence" to Json.Arr(evidence.map { it.toJson() }),
    "decisions" to Json.Arr(
        decisions.map {
            obj(
                "name" to str(it.name),
                "proof" to str(it.proof),
                "over" to str(it.over),
                "also" to str(it.also),
                "takes" to strs(it.takes),
            )
        },
    ),
)

private fun Item.Line.toJson(): Json = obj(
    "name" to str(name),
    "value" to str(value),
    "values" to strs(values),
    "at" to str(at),
    "words" to Json.Bool(words),
    "cut" to Json.Bool(cut),
    "altered" to Json.Bool(altered),
    "sum" to str(sum),
)

private fun Facts.toJson(): Json = obj(
    "v" to str("1"),
    "access" to str(access),
    "access_choices" to strs(accessChoices),
    "account" to str(account),
    "agent" to str(agent),
    "asked_access" to str(askedAccess),
    "carry" to (carry?.toJson() ?: obj()),
    "cwd" to str(cwd),
    "digest" to str(digest),
    "expires_at" to str(expiresAt),
    "from" to str(from),
    "id" to str(id),
    "isolation" to str(isolation),
    "kind" to str(kind),
    "locked" to str(if (locked) "yes" else "no"),
    "model" to str(model),
    "pid" to str(pid),
    "program" to str(program),
    "project" to str(project),
    "read_write" to str(readWrite),
    "reason" to str(reason),
    "repo" to str(repo),
    "requested_at" to str(requestedAt),
    "session" to str(session),
    "session_id" to str(sessionId),
    "short_id" to str(shortId),
    "uid" to str(uid),
    "warnings" to Json.Arr(warnings.map { obj("code" to str(it.code), "text" to str(it.text)) }),
)

private fun Facts.Carry.toJson(): Json =
    obj("home" to str(home), "holds" to strs(holds), "write_to" to strs(writeTo))

private fun Entry.toJson(): Json = obj(
    "v" to Json.Num("1"),
    "id" to str(id),
    "kind" to str(kind),
    "created" to str(created),
    "payload" to payload,
)

private fun obj(vararg members: Pair<String, Json>): Json = Json.Obj(mapOf(*members))

private fun str(text: String): Json = Json.Text(text)

private fun strs(texts: List<String>): Json = Json.Arr(texts.map(Json::Text))
