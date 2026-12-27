package com.arctop.seamless.phone.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTag
import androidx.compose.ui.unit.dp

/** A tab that is not built yet says so, plainly, in this one place. The step that builds the tab deletes its call. */
@Composable
fun ComesNext(tab: String, what: String) {
    Column(
        Modifier.fillMaxSize().padding(horizontal = 20.dp, vertical = Space.l).semantics { testTag = "comes-next" },
        verticalArrangement = Arrangement.spacedBy(Space.m),
    ) {
        Heading(tab)
        Panel {
            Label("Comes next")
            Say("This tab is not built yet.", style = Type.strong)
            Say(what)
        }
    }
}
