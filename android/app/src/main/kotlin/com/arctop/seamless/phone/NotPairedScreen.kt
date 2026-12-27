package com.arctop.seamless.phone

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicText
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.colorResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

/** All there is to see on a phone that belongs to no server. */
@Composable
fun NotPairedScreen() {
    val panel = RoundedCornerShape(16.dp)
    Box(
        modifier = Modifier.fillMaxSize().background(colorResource(R.color.paper)).safeDrawingPadding(),
        contentAlignment = Alignment.Center,
    ) {
        Column(
            modifier = Modifier
                .verticalScroll(rememberScrollState())
                .padding(20.dp)
                .widthIn(max = 480.dp)
                .fillMaxWidth()
                .background(colorResource(R.color.surface), panel)
                .border(1.dp, colorResource(R.color.border_strong), panel)
                .padding(24.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            BasicText(
                text = stringResource(R.string.app_name),
                style = TextStyle(
                    color = colorResource(R.color.brand),
                    fontSize = 14.sp,
                    fontWeight = FontWeight.Medium,
                ),
            )
            BasicText(
                text = stringResource(R.string.not_paired_title),
                modifier = Modifier.semantics { heading() },
                style = TextStyle(color = colorResource(R.color.ink), fontSize = 28.sp, lineHeight = 34.sp),
            )
            BasicText(
                text = stringResource(R.string.not_paired_text),
                style = TextStyle(color = colorResource(R.color.ink_2), fontSize = 16.sp, lineHeight = 24.sp),
            )
            BasicText(
                text = BuildConfig.VERSION_NAME,
                style = TextStyle(color = colorResource(R.color.muted), fontSize = 13.sp),
            )
        }
    }
}
