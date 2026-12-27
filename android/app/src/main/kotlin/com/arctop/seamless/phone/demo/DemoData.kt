package com.arctop.seamless.phone.demo

// The server's own vectors (internal/phonemsg/testdata/vectors): their sealed bytes, base64url, by the vectors' names.
// Made-up data of no deployment. In every build: the demo of a release is made of these too. A test holds this file to
// the vectors byte for byte (DemoDataTest), so that it cannot drift from them.

internal object DemoData {
    class Sealed(val name: String, val sealed: String, val facts: String?)

    val items: List<Sealed> = listOf(
        Sealed(
            "access-lock",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiIiwibmFtZSI6ImNjLzFhMmIiLCJwcm9ncmFtIjoiL29wdC9jbGF1ZGUvdmVyc2lvbnMvMi4xLjMxOSIsIn" +
            "Nlc3Npb24iOiIwMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDAwMSJ9LCJibG9ja3MiOnRydWUsImRlY2lzaW9ucyI6W3siYWxzbyI6IiIsIm5hbWUi" +
            "OiJhcHByb3ZlIiwib3ZlciI6InRoZSByZXF1ZXN0J3MgZGlnZXN0IiwicHJvb2YiOiJhcHByb3Zlci1rZXkiLCJ0YWtlcyI6WyJkdXJhdGlvbi" +
            "IsImFjY2VzcyJdfSx7ImFsc28iOiIiLCJuYW1lIjoiZGVueSIsIm92ZXIiOiIiLCJwcm9vZiI6ImhhbmRzIiwidGFrZXMiOltdfV0sImV2aWRl" +
            "bmNlIjpbeyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoicmVxdWVzdCIsInN1bSI6IiIsInZhbHVlIjoibG9jay" +
            "IsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoicHJvamVjdCIs" +
            "InN1bSI6IiIsInZhbHVlIjoiZXhhbXBsZS1maW5hbmNlIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdC" +
            "I6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJsZWFzZSIsInN1bSI6IiIsInZhbHVlIjoiOGgwbTBzIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNl" +
            "fSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJyZXBvIiwic3VtIjoiIiwidmFsdWUiOiJvcHMiLCJ2YWx1ZX" +
            "MiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6Im1vZGVsIiwic3VtIjoiIiwi" +
            "dmFsdWUiOiJleGFtcGxlLW1vZGVsIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IjIwMjYtMTItMj" +
            "ZUMTI6MTA6MDBaIiwiY3V0IjpmYWxzZSwibmFtZSI6ImV4cGlyZXMiLCJzdW0iOiIiLCJ2YWx1ZSI6IiIsInZhbHVlcyI6W10sIndvcmRzIjpm" +
            "YWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoicmVhc29uIiwic3VtIjoiIiwidmFsdWUiOiJJIG5lZW" +
            "QgdGhlIGludm9pY2VzIHRvIHJlY29uY2lsZSB0aGUgTWFyY2ggbGVkZ2VyLiIsInZhbHVlcyI6W10sIndvcmRzIjp0cnVlfSx7ImFsdGVyZWQi" +
            "OmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJzdW0iLCJzdW0iOiIiLCJ2YWx1ZSI6InNoYTI1Njo0OTM4Njg2ZTk5N2RjYzA2YT" +
            "hmODVhNTNkZWRkMjI4MmRhN2YwMjE3YTgzYzY3NmFmNDU2Njc5OTE3OWFkZTQ1IiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfV0sImlkIjoi" +
            "YWNjZXNzOjAxTUEwMDAwMDAwMDAwMDAwMDAwMDAwMTAxIiwia2luZCI6ImFjY2VzcyIsIm1hcmsiOiIiLCJwcm9qZWN0IjoiZXhhbXBsZS1maW" +
            "5hbmNlIiwicXVlc3Rpb24iOnt9LCJzaW5jZSI6IjIwMjYtMTItMjZUMTE6NTU6MDBaIiwidGhpbmciOiIwMU1BMDAwMDAwMDAwMDAwMDAwMDAw" +
            "MDEwMSIsInRpdGxlIjoiZXhhbXBsZS1maW5hbmNlIiwidiI6MX0",
            "eyJhY2Nlc3MiOiJyZWFkLXdyaXRlIiwiYWNjZXNzX2Nob2ljZXMiOltdLCJhY2NvdW50IjoiIiwiYWdlbnQiOiJDbGF1ZGUgQ29kZSAyLjEuMz" +
            "E5IiwiYXNrZWRfYWNjZXNzIjoiIiwiY2FycnkiOnt9LCJjd2QiOiIvd29yay9vcHMiLCJkaWdlc3QiOiJlYTgyMjJjNTIzYzYxOTlhYzViNmY2" +
            "NTE1NmI4ZDU2NjI3OWIzMDE5MTM1M2MyYjkwZDE0NjRiOGJmMmFlYzk2IiwiZXhwaXJlc19hdCI6IjIwMjYtMTItMjZUMTI6MTA6MDAuMDAwMD" +
            "AwMDAwWiIsImZyb20iOiIiLCJpZCI6IjAxTUEwMDAwMDAwMDAwMDAwMDAwMDAwMTAxIiwiaXNvbGF0aW9uIjoiY29uZmlkZW50aWFsIiwia2lu" +
            "ZCI6InJlcXVlc3QiLCJsb2NrZWQiOiJubyIsIm1vZGVsIjoiZXhhbXBsZS1tb2RlbCIsInBpZCI6IjQyNDIiLCJwcm9ncmFtIjoiL29wdC9jbG" +
            "F1ZGUvdmVyc2lvbnMvMi4xLjMxOSIsInByb2plY3QiOiJleGFtcGxlLWZpbmFuY2UiLCJyZWFkX3dyaXRlIjoiIiwicmVhc29uIjoiSSBuZWVk" +
            "IHRoZSBpbnZvaWNlcyB0byByZWNvbmNpbGUgdGhlIE1hcmNoIGxlZGdlci4iLCJyZXBvIjoib3BzIiwicmVxdWVzdGVkX2F0IjoiMjAyNi0xMi" +
            "0yNlQxMTo1NTowMC4wMDAwMDAwMDBaIiwic2Vzc2lvbiI6ImNjLzFhMmIiLCJzZXNzaW9uX2lkIjoiMDFNQTAwMDAwMDAwMDAwMDAwMDAwMDAw" +
            "MDEiLCJzaG9ydF9pZCI6IlItMDEwMSIsInVpZCI6IjUwMSIsInYiOiIxIiwid2FybmluZ3MiOlt7ImNvZGUiOiJvdGhlcl9wZW5kaW5nIiwidG" +
            "V4dCI6InRoZSBzYW1lIGFnZW50IGlzIGFsc28gYXNraW5nIGZvciBleGFtcGxlLWxlZ2FsIn0seyJjb2RlIjoiY3dkX291dHNpZGVfcmVwbyIs" +
            "InRleHQiOiJ0aGUgc2Vzc2lvbiB3b3JrcyBvdXRzaWRlIGV4YW1wbGUtZmluYW5jZSdzIHJlcG9zaXRvcnkifV19",
        ),
        Sealed(
            "access-refresh",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiIiwibmFtZSI6ImNjLzFhMmIiLCJwcm9ncmFtIjoiL29wdC9jbGF1ZGUvdmVyc2lvbnMvMi4xLjMxOSIsIn" +
            "Nlc3Npb24iOiIwMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDAwMSJ9LCJibG9ja3MiOnRydWUsImRlY2lzaW9ucyI6W3siYWxzbyI6IiIsIm5hbWUi" +
            "OiJhcHByb3ZlIiwib3ZlciI6InRoZSByZXF1ZXN0J3MgZGlnZXN0IiwicHJvb2YiOiJhcHByb3Zlci1rZXkiLCJ0YWtlcyI6WyJkdXJhdGlvbi" +
            "IsImFjY2VzcyJdfSx7ImFsc28iOiIiLCJuYW1lIjoiZGVueSIsIm92ZXIiOiIiLCJwcm9vZiI6ImhhbmRzIiwidGFrZXMiOltdfV0sImV2aWRl" +
            "bmNlIjpbeyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoicmVxdWVzdCIsInN1bSI6IiIsInZhbHVlIjoibG9jay" +
            "IsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoicHJvamVjdCIs" +
            "InN1bSI6IiIsInZhbHVlIjoiZXhhbXBsZS1sZWdhbCIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOi" +
            "IiLCJjdXQiOmZhbHNlLCJuYW1lIjoibGVhc2UiLCJzdW0iOiIiLCJ2YWx1ZSI6IjhoMG0wcyIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0s" +
            "eyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoicmVwbyIsInN1bSI6IiIsInZhbHVlIjoib3BzIiwidmFsdWVzIj" +
            "pbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJtb2RlbCIsInN1bSI6IiIsInZh" +
            "bHVlIjoiZXhhbXBsZS1tb2RlbCIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIyMDI2LTEyLTI2VD" +
            "EyOjExOjAwWiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJleHBpcmVzIiwic3VtIjoiIiwidmFsdWUiOiIiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFs" +
            "c2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6InN1bSIsInN1bSI6IiIsInZhbHVlIjoic2hhMjU2Ojg1Mj" +
            "hlN2IyMTc0OTM3ZmU3YTc0MjNlZTYwMGU5NzNiNjkzODU3OTA5ZWNjZjNjOTRjNjQ4ODg0ODcyZjhlMzciLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6" +
            "ZmFsc2V9XSwiaWQiOiJhY2Nlc3M6MDFNQTAwMDAwMDAwMDAwMDAwMDAwMDAxMDIiLCJraW5kIjoiYWNjZXNzIiwibWFyayI6IiIsInByb2plY3" +
            "QiOiJleGFtcGxlLWxlZ2FsIiwicXVlc3Rpb24iOnt9LCJzaW5jZSI6IjIwMjYtMTItMjZUMTE6NTY6MDBaIiwidGhpbmciOiIwMU1BMDAwMDAw" +
            "MDAwMDAwMDAwMDAwMDEwMiIsInRpdGxlIjoiZXhhbXBsZS1sZWdhbCIsInYiOjF9",
            "eyJhY2Nlc3MiOiJyZWFkLXdyaXRlIiwiYWNjZXNzX2Nob2ljZXMiOltdLCJhY2NvdW50IjoiIiwiYWdlbnQiOiJDbGF1ZGUgQ29kZSAyLjEuMz" +
            "E5IiwiYXNrZWRfYWNjZXNzIjoiIiwiY2FycnkiOnt9LCJjd2QiOiIvd29yay9vcHMiLCJkaWdlc3QiOiI1MmMxMjdlYzEwMDBlZjA4MmYzNWYw" +
            "ZTU5YmE2NWE4Y2Y4NzRmNGUyY2M0MWM5Zjg3Njc3NjAyYTA4MzdkYTE0IiwiZXhwaXJlc19hdCI6IjIwMjYtMTItMjZUMTI6MTE6MDAuMDAwMD" +
            "AwMDAwWiIsImZyb20iOiIiLCJpZCI6IjAxTUEwMDAwMDAwMDAwMDAwMDAwMDAwMTAyIiwiaXNvbGF0aW9uIjoiY29uZmlkZW50aWFsIiwia2lu" +
            "ZCI6InJlZnJlc2giLCJsb2NrZWQiOiJubyIsIm1vZGVsIjoiZXhhbXBsZS1tb2RlbCIsInBpZCI6IjQyNDIiLCJwcm9ncmFtIjoiL29wdC9jbG" +
            "F1ZGUvdmVyc2lvbnMvMi4xLjMxOSIsInByb2plY3QiOiJleGFtcGxlLWxlZ2FsIiwicmVhZF93cml0ZSI6IiIsInJlYXNvbiI6IiIsInJlcG8i" +
            "OiJvcHMiLCJyZXF1ZXN0ZWRfYXQiOiIyMDI2LTEyLTI2VDExOjU2OjAwLjAwMDAwMDAwMFoiLCJzZXNzaW9uIjoiY2MvMWEyYiIsInNlc3Npb2" +
            "5faWQiOiIwMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDAwMSIsInNob3J0X2lkIjoiUi0wMTAyIiwidWlkIjoiNTAxIiwidiI6IjEiLCJ3YXJuaW5n" +
            "cyI6W3siY29kZSI6Im90aGVyX3BlbmRpbmciLCJ0ZXh0IjoidGhlIHNhbWUgYWdlbnQgaXMgYWxzbyBhc2tpbmcgZm9yIGV4YW1wbGUtZmluYW" +
            "5jZSJ9LHsiY29kZSI6ImN3ZF9vdXRzaWRlX3JlcG8iLCJ0ZXh0IjoidGhlIHNlc3Npb24gd29ya3Mgb3V0c2lkZSBleGFtcGxlLWxlZ2FsJ3Mg" +
            "cmVwb3NpdG9yeSJ9LHsiY29kZSI6InJlZnJlc2giLCJ0ZXh0IjoidGhpcyBzZXNzaW9uIGFscmVhZHkgaG9sZHMgYSBsZWFzZSBvbiB0aGUgcH" +
            "JvamVjdDsgYXBwcm92aW5nIHJlcGxhY2VzIGl0In1dfQ",
        ),
        Sealed(
            "access-lock-awkward-text",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiIiwibmFtZSI6IiIsInByb2dyYW0iOiIvdXNyL2xvY2FsL2Jpbi9leGFtcGxlLXRvb2wiLCJzZXNzaW9uIj" +
            "oiIn0sImJsb2NrcyI6dHJ1ZSwiZGVjaXNpb25zIjpbeyJhbHNvIjoiIiwibmFtZSI6ImFwcHJvdmUiLCJvdmVyIjoidGhlIHJlcXVlc3QncyBk" +
            "aWdlc3QiLCJwcm9vZiI6ImFwcHJvdmVyLWtleSIsInRha2VzIjpbImR1cmF0aW9uIiwiYWNjZXNzIl19LHsiYWxzbyI6IiIsIm5hbWUiOiJkZW" +
            "55Iiwib3ZlciI6IiIsInByb29mIjoiaGFuZHMiLCJ0YWtlcyI6W119XSwiZXZpZGVuY2UiOlt7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1" +
            "dCI6ZmFsc2UsIm5hbWUiOiJyZXF1ZXN0Iiwic3VtIjoiIiwidmFsdWUiOiJsb2NrIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdG" +
            "VyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJwcm9qZWN0Iiwic3VtIjoiIiwidmFsdWUiOiJleGFtcGxlLWZpbmFuY2Ui" +
            "LCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6ImxlYXNlIiwic3" +
            "VtIjoiIiwidmFsdWUiOiIxaDBtMHMiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiMjAyNi0xMi0y" +
            "NlQxMjoxMjowMFoiLCJjdXQiOmZhbHNlLCJuYW1lIjoiZXhwaXJlcyIsInN1bSI6IiIsInZhbHVlIjoiIiwidmFsdWVzIjpbXSwid29yZHMiOm" +
            "ZhbHNlfSx7ImFsdGVyZWQiOnRydWUsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6InJlYXNvbiIsInN1bSI6InNoYTI1Njo0ZGNmYjdlM2Rm" +
            "ZWQwNTlkNGViZWUyOTkyNTg4ODdlOGFmZjkwNDgxYWY2NzJlNjEzMDI0MTRkMWEzYzNjMDc2IiwidmFsdWUiOiJxdW90ZSBcIiBiYWNrc2xhc2" +
            "ggXFwgc2xhc2ggLyA8Yj4mIMOpIGXMgSDigqwg8J-YgCBlZGlzcHUuIiwidmFsdWVzIjpbXSwid29yZHMiOnRydWV9LHsiYWx0ZXJlZCI6ZmFs" +
            "c2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6InN1bSIsInN1bSI6IiIsInZhbHVlIjoic2hhMjU2OmFmOTAwYjY4ZjUyNmFiY2ZhYTAwZT" +
            "UzNTJmYWI5MWNhMDQ3MzYyZGY2OWM1NmVlMjIwM2JjMmViYjcxYzQ1ZmEiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9XSwiaWQiOiJhY2Nl" +
            "c3M6MDFNQTAwMDAwMDAwMDAwMDAwMDAwMDAxMDMiLCJraW5kIjoiYWNjZXNzIiwibWFyayI6IiIsInByb2plY3QiOiJleGFtcGxlLWZpbmFuY2" +
            "UiLCJxdWVzdGlvbiI6e30sInNpbmNlIjoiMjAyNi0xMi0yNlQxMTo1NzowMFoiLCJ0aGluZyI6IjAxTUEwMDAwMDAwMDAwMDAwMDAwMDAwMTAz" +
            "IiwidGl0bGUiOiJleGFtcGxlLWZpbmFuY2UiLCJ2IjoxfQ",
            "eyJhY2Nlc3MiOiJyZWFkLXdyaXRlIiwiYWNjZXNzX2Nob2ljZXMiOltdLCJhY2NvdW50IjoiIiwiYWdlbnQiOiIiLCJhc2tlZF9hY2Nlc3MiOi" +
            "IiLCJjYXJyeSI6e30sImN3ZCI6IiIsImRpZ2VzdCI6IjkyZWVlYTIwY2Y0YTdlMzU2MDgzYmFiMjhjZjlhZWJiNTIzODFmNDE1Y2IwNzAyNDY0" +
            "MzAzNzI4ZTJjOGFiYWQiLCJleHBpcmVzX2F0IjoiMjAyNi0xMi0yNlQxMjoxMjowMC4wMDAwMDAwMDBaIiwiZnJvbSI6IiIsImlkIjoiMDFNQT" +
            "AwMDAwMDAwMDAwMDAwMDAwMDAxMDMiLCJpc29sYXRpb24iOiJjb25maWRlbnRpYWwiLCJraW5kIjoicmVxdWVzdCIsImxvY2tlZCI6Im5vIiwi" +
            "bW9kZWwiOiIiLCJwaWQiOiI0MzQzIiwicHJvZ3JhbSI6Ii91c3IvbG9jYWwvYmluL2V4YW1wbGUtdG9vbCIsInByb2plY3QiOiJleGFtcGxlLW" +
            "ZpbmFuY2UiLCJyZWFkX3dyaXRlIjoiIiwicmVhc29uIjoicXVvdGUgXCIgYmFja3NsYXNoIFxcIHNsYXNoIC8gPGI-Jlx0XG5cdTAwMDFcdTAw" +
            "MWZ_IMOpIGXMgSDigqwg8J-YgCDigKjigK5lZGlzcHXigKwuIiwicmVwbyI6IiIsInJlcXVlc3RlZF9hdCI6IjIwMjYtMTItMjZUMTE6NTc6MD" +
            "AuMDAwMDAwMDAwWiIsInNlc3Npb24iOiIiLCJzZXNzaW9uX2lkIjoiIiwic2hvcnRfaWQiOiJSLTAxMDMiLCJ1aWQiOiI1MDEiLCJ2IjoiMSIs" +
            "Indhcm5pbmdzIjpbeyJjb2RlIjoibm9fc2Vzc2lvbiIsInRleHQiOiJubyBzZXNzaW9uIG5hbWVkIHRoaXMgYWdlbnQ7IGl0cyBjd2QgYW5kIG" +
            "1vZGVsIGFyZSB1bmtub3duIn1dfQ",
        ),
        Sealed(
            "access-grant",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiIiwibmFtZSI6ImNjLzVlNmYiLCJwcm9ncmFtIjoiL29wdC9jbGF1ZGUvdmVyc2lvbnMvMi4xLjMxOSIsIn" +
            "Nlc3Npb24iOiIwMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDAwMyJ9LCJibG9ja3MiOnRydWUsImRlY2lzaW9ucyI6W3siYWxzbyI6IiIsIm5hbWUi" +
            "OiJhcHByb3ZlIiwib3ZlciI6InRoZSByZXF1ZXN0J3MgZGlnZXN0IiwicHJvb2YiOiJhcHByb3Zlci1rZXkiLCJ0YWtlcyI6WyJkdXJhdGlvbi" +
            "IsImFjY2VzcyJdfSx7ImFsc28iOiIiLCJuYW1lIjoiZGVueSIsIm92ZXIiOiIiLCJwcm9vZiI6ImhhbmRzIiwidGFrZXMiOltdfV0sImV2aWRl" +
            "bmNlIjpbeyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoicmVxdWVzdCIsInN1bSI6IiIsInZhbHVlIjoiZ3Jhbn" +
            "QiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6InByb2plY3Qi" +
            "LCJzdW0iOiIiLCJ2YWx1ZSI6ImV4YW1wbGUtZmluYW5jZSIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYX" +
            "QiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoiZnJvbV9wcm9qZWN0Iiwic3VtIjoiIiwidmFsdWUiOiJleGFtcGxlLWxlZ2FsIiwidmFsdWVzIjpb" +
            "XSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJhY2Nlc3MiLCJzdW0iOiIiLCJ2YW" +
            "x1ZSI6IndyaXRlIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUi" +
            "OiJsZWFzZSIsInN1bSI6IiIsInZhbHVlIjoiOGgwbTBzIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdC" +
            "I6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJyZXBvIiwic3VtIjoiIiwidmFsdWUiOiJsZWdhbCIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0s" +
            "eyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoibW9kZWwiLCJzdW0iOiIiLCJ2YWx1ZSI6ImV4YW1wbGUtbW9kZW" +
            "wiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiMjAyNi0xMi0yNlQxMjoxMjowMFoiLCJjdXQiOmZh" +
            "bHNlLCJuYW1lIjoiZXhwaXJlcyIsInN1bSI6IiIsInZhbHVlIjoiIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbH" +
            "NlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJyZWFzb24iLCJzdW0iOiIiLCJ2YWx1ZSI6IkNvcHkgdGhlIGNvbnRyYWN0IG51bWJlcnMg" +
            "aW50byB0aGUgbGVkZ2VyLiIsInZhbHVlcyI6W10sIndvcmRzIjp0cnVlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm" +
            "5hbWUiOiJzdW0iLCJzdW0iOiIiLCJ2YWx1ZSI6InNoYTI1NjoyODRmODY2ODc1ZjYxMTY0YWFhYjJhNmE0NDVjN2VhYmJlMmE4NDVhMWFhZmQ2" +
            "OWViNTgwZjY4MDJiNDlmZWM3IiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfV0sImlkIjoiYWNjZXNzOjAxTUEwMDAwMDAwMDAwMDAwMDAwMD" +
            "AwMTA0Iiwia2luZCI6ImFjY2VzcyIsIm1hcmsiOiIiLCJwcm9qZWN0IjoiZXhhbXBsZS1maW5hbmNlIiwicXVlc3Rpb24iOnt9LCJzaW5jZSI6" +
            "IjIwMjYtMTItMjZUMTE6NTc6MDBaIiwidGhpbmciOiIwMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDEwNCIsInRpdGxlIjoiZXhhbXBsZS1maW5hbm" +
            "NlIiwidiI6MX0",
            "eyJhY2Nlc3MiOiJyZWFkLW9ubHkiLCJhY2Nlc3NfY2hvaWNlcyI6WyJyZWFkLW9ubHkiLCJyZWFkLXdyaXRlIl0sImFjY291bnQiOiIiLCJhZ2" +
            "VudCI6IkNsYXVkZSBDb2RlIDIuMS4zMTkiLCJhc2tlZF9hY2Nlc3MiOiJyZWFkLXdyaXRlIiwiY2FycnkiOnsiaG9sZHMiOlsiZXhhbXBsZS1m" +
            "aW5hbmNlIiwiZXhhbXBsZS1sZWdhbCJdLCJob21lIjoiZXhhbXBsZS1sZWdhbCIsIndyaXRlX3RvIjpbImV4YW1wbGUtbGVnYWwiXX0sImN3ZC" +
            "I6Ii93b3JrL2xlZ2FsIiwiZGlnZXN0IjoiYWNkZGQwMzQzMjljYjE4NzE2YmJhNTE4ZWFiODRkMmZhYjg2Y2UwZDhlYTY5ODRjODgyOGRmYTRi" +
            "YjQwM2FhYiIsImV4cGlyZXNfYXQiOiIyMDI2LTEyLTI2VDEyOjEyOjAwLjAwMDAwMDAwMFoiLCJmcm9tIjoiZXhhbXBsZS1sZWdhbCIsImlkIj" +
            "oiMDFNQTAwMDAwMDAwMDAwMDAwMDAwMDAxMDQiLCJpc29sYXRpb24iOiJjb25maWRlbnRpYWwiLCJraW5kIjoiZ3JhbnQiLCJsb2NrZWQiOiJ5" +
            "ZXMiLCJtb2RlbCI6ImV4YW1wbGUtbW9kZWwiLCJwaWQiOiI0NDQ0IiwicHJvZ3JhbSI6Ii9vcHQvY2xhdWRlL3ZlcnNpb25zLzIuMS4zMTkiLC" +
            "Jwcm9qZWN0IjoiZXhhbXBsZS1maW5hbmNlIiwicmVhZF93cml0ZSI6ImNvbnRlbnQgZnJvbSBleGFtcGxlLWZpbmFuY2UgbWF5IGJlIGNvcGll" +
            "ZCBpbnRvIGV4YW1wbGUtbGVnYWwsIGFuZCBpdCBtYXkgY2hhbmdlIGV4YW1wbGUtZmluYW5jZSdzIHRhc2tzLCBtZW1vcmllcyBhbmQgbm90ZX" +
            "M7IGNvbnRlbnQgZnJvbSBleGFtcGxlLWxlZ2FsIG1heSBiZSBjb3BpZWQgaW50byBleGFtcGxlLWZpbmFuY2UiLCJyZWFzb24iOiJDb3B5IHRo" +
            "ZSBjb250cmFjdCBudW1iZXJzIGludG8gdGhlIGxlZGdlci4iLCJyZXBvIjoibGVnYWwiLCJyZXF1ZXN0ZWRfYXQiOiIyMDI2LTEyLTI2VDExOj" +
            "U3OjAwLjAwMDAwMDAwMFoiLCJzZXNzaW9uIjoiY2MvNWU2ZiIsInNlc3Npb25faWQiOiIwMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDAwMyIsInNo" +
            "b3J0X2lkIjoiUi0wMTA0IiwidWlkIjoiNTAxIiwidiI6IjEiLCJ3YXJuaW5ncyI6W3siY29kZSI6ImNvcHlfaW50byIsInRleHQiOiJjb250ZW" +
            "50IGZyb20gZXhhbXBsZS1maW5hbmNlIG1heSBiZSBjb3BpZWQgaW50byBleGFtcGxlLWxlZ2FsIn0seyJjb2RlIjoic2Vzc2lvbl90YWludGVk" +
            "IiwidGV4dCI6InRoZSBzZXNzaW9uIHJlYWQgdGV4dCBmcm9tIG91dHNpZGUgKGEgd2ViIHBhZ2UsIGEgZmlsZSBpdCB3YXMgaGFuZGVkKTogaX" +
            "RzIHJlYXNvbiBtYXkgbm90IGJlIGl0cyBvd24ifSx7ImNvZGUiOiJjd2Rfb3V0c2lkZV9yZXBvIiwidGV4dCI6InRoZSBzZXNzaW9uIHdvcmtz" +
            "IG91dHNpZGUgZXhhbXBsZS1sZWdhbCdzIHJlcG9zaXRvcnkifV19",
        ),
        Sealed(
            "access-grant-read-only",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiIiwibmFtZSI6ImNjLzFhMmIiLCJwcm9ncmFtIjoiL29wdC9jbGF1ZGUvdmVyc2lvbnMvMi4xLjMxOSIsIn" +
            "Nlc3Npb24iOiIwMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDAwMSJ9LCJibG9ja3MiOnRydWUsImRlY2lzaW9ucyI6W3siYWxzbyI6IiIsIm5hbWUi" +
            "OiJhcHByb3ZlIiwib3ZlciI6InRoZSByZXF1ZXN0J3MgZGlnZXN0IiwicHJvb2YiOiJhcHByb3Zlci1rZXkiLCJ0YWtlcyI6WyJkdXJhdGlvbi" +
            "IsImFjY2VzcyJdfSx7ImFsc28iOiIiLCJuYW1lIjoiZGVueSIsIm92ZXIiOiIiLCJwcm9vZiI6ImhhbmRzIiwidGFrZXMiOltdfV0sImV2aWRl" +
            "bmNlIjpbeyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoicmVxdWVzdCIsInN1bSI6IiIsInZhbHVlIjoiZ3Jhbn" +
            "QiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6InByb2plY3Qi" +
            "LCJzdW0iOiIiLCJ2YWx1ZSI6ImV4YW1wbGUtbGVnYWwiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0Ij" +
            "oiIiwiY3V0IjpmYWxzZSwibmFtZSI6ImZyb21fcHJvamVjdCIsInN1bSI6IiIsInZhbHVlIjoiZXhhbXBsZS1vcHMiLCJ2YWx1ZXMiOltdLCJ3" +
            "b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6ImFjY2VzcyIsInN1bSI6IiIsInZhbHVlIj" +
            "oicmVhZCIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoibGVh" +
            "c2UiLCJzdW0iOiIiLCJ2YWx1ZSI6IjhoMG0wcyIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLC" +
            "JjdXQiOmZhbHNlLCJuYW1lIjoibW9kZWwiLCJzdW0iOiIiLCJ2YWx1ZSI6ImV4YW1wbGUtbW9kZWwiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFs" +
            "c2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiMjAyNi0xMi0yNlQxMjoxMzowMFoiLCJjdXQiOmZhbHNlLCJuYW1lIjoiZXhwaXJlcyIsInN1bS" +
            "I6IiIsInZhbHVlIjoiIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5h" +
            "bWUiOiJyZWFzb24iLCJzdW0iOiIiLCJ2YWx1ZSI6IlJlYWQgdGhlIHJldGVudGlvbiBydWxlcy4iLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6dHJ1ZX" +
            "0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoic3VtIiwic3VtIjoiIiwidmFsdWUiOiJzaGEyNTY6MTBkZTgy" +
            "OTc0Y2YwODQ3YzcxMjViOTA1MThkYWRhNzczN2IyM2RiYWM0NmMxMDk4ZjYyYzE3Y2U2MGRkMWI2OCIsInZhbHVlcyI6W10sIndvcmRzIjpmYW" +
            "xzZX1dLCJpZCI6ImFjY2VzczowMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDEwNSIsImtpbmQiOiJhY2Nlc3MiLCJtYXJrIjoiIiwicHJvamVjdCI6" +
            "ImV4YW1wbGUtbGVnYWwiLCJxdWVzdGlvbiI6e30sInNpbmNlIjoiMjAyNi0xMi0yNlQxMTo1ODowMFoiLCJ0aGluZyI6IjAxTUEwMDAwMDAwMD" +
            "AwMDAwMDAwMDAwMTA1IiwidGl0bGUiOiJleGFtcGxlLWxlZ2FsIiwidiI6MX0",
            "eyJhY2Nlc3MiOiJyZWFkLW9ubHkiLCJhY2Nlc3NfY2hvaWNlcyI6W10sImFjY291bnQiOiIiLCJhZ2VudCI6IkNsYXVkZSBDb2RlIDIuMS4zMT" +
            "kiLCJhc2tlZF9hY2Nlc3MiOiIiLCJjYXJyeSI6e30sImN3ZCI6IiIsImRpZ2VzdCI6ImViMTZmNzY5MGY5ZTBhNTg4YmE3MDc0NDBmN2UyZDUw" +
            "ZDNiMWM3OTI5NDA4N2M5ZDczYzRjODhlMmYyZjI3ZGIiLCJleHBpcmVzX2F0IjoiMjAyNi0xMi0yNlQxMjoxMzowMC4wMDAwMDAwMDBaIiwiZn" +
            "JvbSI6ImV4YW1wbGUtb3BzIiwiaWQiOiIwMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDEwNSIsImlzb2xhdGlvbiI6ImNvbmZpZGVudGlhbCIsImtp" +
            "bmQiOiJncmFudCIsImxvY2tlZCI6InllcyIsIm1vZGVsIjoiZXhhbXBsZS1tb2RlbCIsInBpZCI6IjQ1NDUiLCJwcm9ncmFtIjoiL29wdC9jbG" +
            "F1ZGUvdmVyc2lvbnMvMi4xLjMxOSIsInByb2plY3QiOiJleGFtcGxlLWxlZ2FsIiwicmVhZF93cml0ZSI6IiIsInJlYXNvbiI6IlJlYWQgdGhl" +
            "IHJldGVudGlvbiBydWxlcy4iLCJyZXBvIjoiIiwicmVxdWVzdGVkX2F0IjoiMjAyNi0xMi0yNlQxMTo1ODowMC4wMDAwMDAwMDBaIiwic2Vzc2" +
            "lvbiI6ImNjLzFhMmIiLCJzZXNzaW9uX2lkIjoiMDFNQTAwMDAwMDAwMDAwMDAwMDAwMDAwMDEiLCJzaG9ydF9pZCI6IlItMDEwNSIsInVpZCI6" +
            "IjUwMSIsInYiOiIxIiwid2FybmluZ3MiOlt7ImNvZGUiOiJjb3B5X2ludG8iLCJ0ZXh0IjoiY29udGVudCBmcm9tIGV4YW1wbGUtbGVnYWwgbW" +
            "F5IGJlIGNvcGllZCBpbnRvIGV4YW1wbGUtb3BzJ3MgbWVtb3JpZXMifV19",
        ),
        Sealed(
            "access-move",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiIiwibmFtZSI6ImNjLzFhMmIiLCJwcm9ncmFtIjoiL29wdC9jbGF1ZGUvdmVyc2lvbnMvMi4xLjMxOSIsIn" +
            "Nlc3Npb24iOiIwMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDAwMSJ9LCJibG9ja3MiOnRydWUsImRlY2lzaW9ucyI6W3siYWxzbyI6IiIsIm5hbWUi" +
            "OiJhcHByb3ZlIiwib3ZlciI6InRoZSByZXF1ZXN0J3MgZGlnZXN0IiwicHJvb2YiOiJhcHByb3Zlci1rZXkiLCJ0YWtlcyI6WyJkdXJhdGlvbi" +
            "IsImFjY2VzcyJdfSx7ImFsc28iOiIiLCJuYW1lIjoiZGVueSIsIm92ZXIiOiIiLCJwcm9vZiI6ImhhbmRzIiwidGFrZXMiOltdfV0sImV2aWRl" +
            "bmNlIjpbeyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoicmVxdWVzdCIsInN1bSI6IiIsInZhbHVlIjoibW92ZS" +
            "IsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoicHJvamVjdCIs" +
            "InN1bSI6IiIsInZhbHVlIjoiZXhhbXBsZS12YXVsdCIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOi" +
            "IiLCJjdXQiOmZhbHNlLCJuYW1lIjoibGVhc2UiLCJzdW0iOiIiLCJ2YWx1ZSI6IjhoMG0wcyIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0s" +
            "eyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoibW9kZWwiLCJzdW0iOiIiLCJ2YWx1ZSI6ImV4YW1wbGUtbW9kZW" +
            "wiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiMjAyNi0xMi0yNlQxMjoxMzowMFoiLCJjdXQiOmZh" +
            "bHNlLCJuYW1lIjoiZXhwaXJlcyIsInN1bSI6IiIsInZhbHVlIjoiIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbH" +
            "NlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJyZWFzb24iLCJzdW0iOiIiLCJ2YWx1ZSI6Ildvcmsgb24gdGhlIGtleSBjZXJlbW9ueSBm" +
            "cm9tIGhlcmUgb24uIiwidmFsdWVzIjpbXSwid29yZHMiOnRydWV9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZS" +
            "I6InN1bSIsInN1bSI6IiIsInZhbHVlIjoic2hhMjU2OjYxZmI0MjI3YWFmOTc2MjU5MjBmZjEzM2E1Njk4ODRkMWQxNDkwM2RjNzM5ODliNjVj" +
            "NmVmNWJlZTkwYmMwYzkiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9XSwiaWQiOiJhY2Nlc3M6MDFNQTAwMDAwMDAwMDAwMDAwMDAwMDAxMD" +
            "YiLCJraW5kIjoiYWNjZXNzIiwibWFyayI6IiIsInByb2plY3QiOiJleGFtcGxlLXZhdWx0IiwicXVlc3Rpb24iOnt9LCJzaW5jZSI6IjIwMjYt" +
            "MTItMjZUMTE6NTg6MDBaIiwidGhpbmciOiIwMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDEwNiIsInRpdGxlIjoiZXhhbXBsZS12YXVsdCIsInYiOj" +
            "F9",
            "eyJhY2Nlc3MiOiJyZWFkLXdyaXRlIiwiYWNjZXNzX2Nob2ljZXMiOltdLCJhY2NvdW50IjoiIiwiYWdlbnQiOiJDbGF1ZGUgQ29kZSAyLjEuMz" +
            "E5IiwiYXNrZWRfYWNjZXNzIjoiIiwiY2FycnkiOnsiaG9sZHMiOlsiZXhhbXBsZS1sZWdhbCIsImV4YW1wbGUtdmF1bHQiXSwiaG9tZSI6IiIs" +
            "IndyaXRlX3RvIjpbImV4YW1wbGUtdmF1bHQiXX0sImN3ZCI6IiIsImRpZ2VzdCI6ImZmMTljNTAzOWVkN2RkN2E0MDUxZWYyMzdjNDcwZjI4Yj" +
            "NjYjVlZjFhYTcwZDBkMzlmMTkxMjQ4YzJhNmRmNmYiLCJleHBpcmVzX2F0IjoiMjAyNi0xMi0yNlQxMjoxMzowMC4wMDAwMDAwMDBaIiwiZnJv" +
            "bSI6IiIsImlkIjoiMDFNQTAwMDAwMDAwMDAwMDAwMDAwMDAxMDYiLCJpc29sYXRpb24iOiJzZWFsZWQiLCJraW5kIjoibW92ZSIsImxvY2tlZC" +
            "I6Im5vIiwibW9kZWwiOiJleGFtcGxlLW1vZGVsIiwicGlkIjoiNDY0NiIsInByb2dyYW0iOiIvb3B0L2NsYXVkZS92ZXJzaW9ucy8yLjEuMzE5" +
            "IiwicHJvamVjdCI6ImV4YW1wbGUtdmF1bHQiLCJyZWFkX3dyaXRlIjoiIiwicmVhc29uIjoiV29yayBvbiB0aGUga2V5IGNlcmVtb255IGZyb2" +
            "0gaGVyZSBvbi4iLCJyZXBvIjoiIiwicmVxdWVzdGVkX2F0IjoiMjAyNi0xMi0yNlQxMTo1ODowMC4wMDAwMDAwMDBaIiwic2Vzc2lvbiI6ImNj" +
            "LzFhMmIiLCJzZXNzaW9uX2lkIjoiMDFNQTAwMDAwMDAwMDAwMDAwMDAwMDAwMDEiLCJzaG9ydF9pZCI6IlItMDEwNiIsInVpZCI6IjUwMSIsIn" +
            "YiOiIxIiwid2FybmluZ3MiOlt7ImNvZGUiOiJtb3ZlIiwidGV4dCI6IlRoaXMgYWdlbnQgaGFzIHdvcmtlZCBpbiB0aGUgZ2xvYmFsIHNjb3Bl" +
            "IGFuZCByZWFkIGV4YW1wbGUtbGVnYWwuIElmIHlvdSBhcHByb3ZlLCBpdCB3b3JrcyBpbiBleGFtcGxlLXZhdWx0IGZyb20gbm93IG9uLCBhbm" +
            "Qgd2hhdCBpdCBzYXcgbWF5IGJlIHdyaXR0ZW4gaW50byBleGFtcGxlLXZhdWx0LiBleGFtcGxlLXZhdWx0IGlzIHNlYWxlZCwgc28gbm90aGlu" +
            "ZyBlbnRlcnMgaXQgb3RoZXJ3aXNlOiBhcHByb3ZpbmcgbGV0cyBpbiB3aGF0IHRoaXMgYWdlbnQgY2FycmllcyBmcm9tIHRoZSBnbG9iYWwgc2" +
            "NvcGUgYW5kIGV4YW1wbGUtbGVnYWwuIEl0IGNhbiBubyBsb25nZXIgd3JpdGUgdG8gdGhlIGdsb2JhbCBzY29wZSB1bnRpbCB0aGUgYWdlbnQg" +
            "cHJvY2VzcyBleGl0cy4ifV19",
        ),
        Sealed(
            "access-tab",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiX2V4YW1wbGVfYWdlbnQiLCJuYW1lIjoiY2MvMWEyYiIsInByb2dyYW0iOiIvb3B0L2NsYXVkZS92ZXJzaW" +
            "9ucy8yLjEuMzE5Iiwic2Vzc2lvbiI6IjAxTUEwMDAwMDAwMDAwMDAwMDAwMDAwMDAxIn0sImJsb2NrcyI6dHJ1ZSwiZGVjaXNpb25zIjpbeyJh" +
            "bHNvIjoiIiwibmFtZSI6ImFwcHJvdmUiLCJvdmVyIjoidGhlIHJlcXVlc3QncyBkaWdlc3QiLCJwcm9vZiI6ImFwcHJvdmVyLWtleSIsInRha2" +
            "VzIjpbImR1cmF0aW9uIiwiYWNjZXNzIl19LHsiYWxzbyI6IiIsIm5hbWUiOiJkZW55Iiwib3ZlciI6IiIsInByb29mIjoiaGFuZHMiLCJ0YWtl" +
            "cyI6W119XSwiZXZpZGVuY2UiOlt7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJyZXF1ZXN0Iiwic3VtIjoiIi" +
            "widmFsdWUiOiJncmFudCIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJu" +
            "YW1lIjoicHJvamVjdCIsInN1bSI6IiIsInZhbHVlIjoiZXhhbXBsZS1sZWdhbCIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcm" +
            "VkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoiZnJvbV9wcm9qZWN0Iiwic3VtIjoiIiwidmFsdWUiOiJleGFtcGxlLW9wcyIs" +
            "InZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoiYWNjZXNzIiwic3" +
            "VtIjoiIiwidmFsdWUiOiJ3cml0ZSIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZh" +
            "bHNlLCJuYW1lIjoibGVhc2UiLCJzdW0iOiIiLCJ2YWx1ZSI6IjhoMG0wcyIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIj" +
            "pmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoicmVwbyIsInN1bSI6IiIsInZhbHVlIjoib3BzIiwidmFsdWVzIjpbXSwid29yZHMi" +
            "OmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJtb2RlbCIsInN1bSI6IiIsInZhbHVlIjoiZXhhbX" +
            "BsZS1tb2RlbCIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIyMDI2LTEyLTI2VDEyOjE0OjAwWiIs" +
            "ImN1dCI6ZmFsc2UsIm5hbWUiOiJleHBpcmVzIiwic3VtIjoiIiwidmFsdWUiOiIiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZX" +
            "JlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6InJlYXNvbiIsInN1bSI6IiIsInZhbHVlIjoiRmlsZSB0aGUgYXVkaXQncyBv" +
            "cGVuIHBvaW50cy4iLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6dHJ1ZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIj" +
            "oic3VtIiwic3VtIjoiIiwidmFsdWUiOiJzaGEyNTY6M2ZmMDVhMzJjMGMxMDkyZDk0OWU0YzQ4ZDNmYTFmYTJhYjI3YjA2YTgxOTY3MmRjMmUz" +
            "Nzk3Njk5NThmNDA5MSIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX1dLCJpZCI6ImFjY2VzczowMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDEwNy" +
            "IsImtpbmQiOiJhY2Nlc3MiLCJtYXJrIjoiIiwicHJvamVjdCI6ImV4YW1wbGUtbGVnYWwiLCJxdWVzdGlvbiI6e30sInNpbmNlIjoiMjAyNi0x" +
            "Mi0yNlQxMTo1OTowMFoiLCJ0aGluZyI6IjAxTUEwMDAwMDAwMDAwMDAwMDAwMDAwMTA3IiwidGl0bGUiOiJleGFtcGxlLWxlZ2FsIiwidiI6MX" +
            "0",
            "eyJhY2Nlc3MiOiJyZWFkLXdyaXRlIiwiYWNjZXNzX2Nob2ljZXMiOltdLCJhY2NvdW50IjoiX2V4YW1wbGVfYWdlbnQiLCJhZ2VudCI6IkNsYX" +
            "VkZSBDb2RlIDIuMS4zMTkiLCJhc2tlZF9hY2Nlc3MiOiIiLCJjYXJyeSI6eyJob2xkcyI6WyJleGFtcGxlLWxlZ2FsIl0sImhvbWUiOiJleGFt" +
            "cGxlLW9wcyIsIndyaXRlX3RvIjpbImV4YW1wbGUtbGVnYWwiXX0sImN3ZCI6Ii93b3JrL29wcyIsImRpZ2VzdCI6ImM0MGJiZGRmNWM3MWU0Zj" +
            "hmNDIwNWNkMTJjMmE0MTkzNDA3NTY1M2VkNTcyMTEyZTIwMzVlYmU0YmZhYzkyNzAiLCJleHBpcmVzX2F0IjoiMjAyNi0xMi0yNlQxMjoxNDow" +
            "MC4wMDAwMDAwMDBaIiwiZnJvbSI6ImV4YW1wbGUtb3BzIiwiaWQiOiIwMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDEwNyIsImlzb2xhdGlvbiI6Im" +
            "NvbmZpZGVudGlhbCIsImtpbmQiOiJncmFudCIsImxvY2tlZCI6InllcyIsIm1vZGVsIjoiZXhhbXBsZS1tb2RlbCIsInBpZCI6IjQ3NDciLCJw" +
            "cm9ncmFtIjoiL29wdC9jbGF1ZGUvdmVyc2lvbnMvMi4xLjMxOSIsInByb2plY3QiOiJleGFtcGxlLWxlZ2FsIiwicmVhZF93cml0ZSI6IiIsIn" +
            "JlYXNvbiI6IkZpbGUgdGhlIGF1ZGl0J3Mgb3BlbiBwb2ludHMuIiwicmVwbyI6Im9wcyIsInJlcXVlc3RlZF9hdCI6IjIwMjYtMTItMjZUMTE6" +
            "NTk6MDAuMDAwMDAwMDAwWiIsInNlc3Npb24iOiJjYy8xYTJiIiwic2Vzc2lvbl9pZCI6IjAxTUEwMDAwMDAwMDAwMDAwMDAwMDAwMDAxIiwic2" +
            "hvcnRfaWQiOiJSLTAxMDciLCJ1aWQiOiI1MDIiLCJ2IjoiMSIsIndhcm5pbmdzIjpbeyJjb2RlIjoidGFiIiwidGV4dCI6InRoaXMgb3BlbnMg" +
            "ZXhhbXBsZS1sZWdhbCB0byBvbmUgYWdlbnQgdGFiIG9mIHJlc3RyaWN0ZWQgYWNjb3VudCBfZXhhbXBsZV9hZ2VudCwgcmVhZGluZyBhbmQgd3" +
            "JpdGluZyBpbnNpZGUgZXhhbXBsZS1sZWdhbCwgdW50aWwgdGhhdCB0YWIncyBzZXNzaW9uIGVuZHMgb3IgdGhlIHRpbWUgY2hvc2VuLCB3aGlj" +
            "aGV2ZXIgY29tZXMgZmlyc3Q7IHdoaWxlIGl0IGxhc3RzIHRoZSB0YWIgd3JpdGVzIG9ubHkgaW5zaWRlIGV4YW1wbGUtbGVnYWwsIGFuZCBhZn" +
            "RlciBpdCBlbmRzIHRoZSB0YWIgd3JpdGVzIG5vd2hlcmUuIE9ubHkgYSBwYXNza2V5IG9yIHNlYW0gYXBwcm92ZSBpbiBhIHRlcm1pbmFsIG9m" +
            "IHlvdXIgb3duIGFwcHJvdmVzIGl0OiB0aGUgaW4tc2Vzc2lvbiBUb3VjaCBJRCBkaWFsb2cgaXMgbm90IG9mZmVyZWQgZm9yIGl0OiB0aGUgYX" +
            "Bwcm92ZXIga2V5IGxpdmVzIGluIHRoZSBvd25lcidzIGFjY291bnQsIG5vdCB0aGlzIG9uZSJ9LHsiY29kZSI6ImN3ZF9vdXRzaWRlX3JlcG8i" +
            "LCJ0ZXh0IjoidGhlIHNlc3Npb24gd29ya3Mgb3V0c2lkZSBleGFtcGxlLW9wcydzIHJlcG9zaXRvcnkifV19",
        ),
        Sealed(
            "held-write-hidden-character",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiIiwibmFtZSI6ImNjLzFhMmIiLCJwcm9ncmFtIjoiIiwic2Vzc2lvbiI6IjAxTUEwMDAwMDAwMDAwMDAwMD" +
            "AwMDAwMDAxIn0sImJsb2NrcyI6dHJ1ZSwiZGVjaXNpb25zIjpbeyJhbHNvIjoiIiwibmFtZSI6InJlbGVhc2UiLCJvdmVyIjoiIiwicHJvb2Yi" +
            "OiJoYW5kcyIsInRha2VzIjpbXX0seyJhbHNvIjoiIiwibmFtZSI6ImRpc2NhcmQiLCJvdmVyIjoiIiwicHJvb2YiOiJoYW5kcyIsInRha2VzIj" +
            "pbXX1dLCJldmlkZW5jZSI6W3siYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6Im9wIiwic3VtIjoiIiwidmFsdWUi" +
            "OiJ3cml0ZSIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoidG" +
            "9vbCIsInN1bSI6IiIsInZhbHVlIjoibWVtb3J5X3dyaXRlIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJh" +
            "dCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJpdGVtX2tpbmQiLCJzdW0iOiIiLCJ2YWx1ZSI6Im1lbW9yeSIsInZhbHVlcyI6W10sIndvcmRzIj" +
            "pmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoibmFtZSIsInN1bSI6IiIsInZhbHVlIjoicmVsZWFz" +
            "ZS13aW5kb3ciLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6Im" +
            "1lbW9yeV9raW5kIiwic3VtIjoiIiwidmFsdWUiOiJjb252ZW50aW9uIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZh" +
            "bHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJyZWFzb25zIiwic3VtIjoiIiwidmFsdWUiOiIiLCJ2YWx1ZXMiOlsib3V0c2lkZS10ZX" +
            "h0Il0sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjp0cnVlLCJhdCI6IiIsImN1dCI6dHJ1ZSwibmFtZSI6ImNvbnRlbnQiLCJzdW0iOiJzaGEy" +
            "NTY6NTFiYmVhMWJjODRiZWM3MGZhY2I0OTgyNzUwYjU3MDE2OGEzZWM2ZjYyMDZlNDQ5ZDk3N2Q1NTA0MGUwMzEzMyIsInZhbHVlIjoiUmVsZW" +
            "FzZSBvbiBUdWVzZGF5IG9ubHkuIEFzayBmaXJzdC4gQXNrIGZpcnN0LiBBc2sgZmlyc3QuIEFzayBmaXJzdC4gQXNrIGZpcnN0LiBBc2sgZmly" +
            "c3QuIEFzayBmaXJzdC4gQXNrIGZpcnN0LiBBc2sgZmlyc3QuIEFzayBmaXJzdC4gQXNrIGZpcnN0LiBBc2sgZmlyc3QuIEFzayBmaXJzdC4gQX" +
            "NrIGZpcnN0LiBBc2sgZmlyc3QuIEFzayBmaXJzdC4gQXNrIGZpcnN0LiBBc2sgZmlyc3QuIEFzayBmaXJzdC4gQXNrIGZpcnN0LiBBc2sgZmly" +
            "c3QuIEFzayBmaXJzdC4gQXNrIGZpcnN0LiBBc2sgZmlyc3QuIEFzayBmaXJzdC4gQXNrIGZpcnN0LiBBc2sgZmlyc3QuIEFzayBmaXJzdC4gQX" +
            "NrIGZpcnN0LiBBc2sgZmlyc3QuIEFzayBmaXJzdC4gQXNrIGZpcnN0LiBBc2sgZmlyc3QuIEFzayBmaXJzdC4gQXNrIGZpcnN0LiBBc2sgZmly" +
            "c3QuIEFzayBmaXJzdC4gQXNrIGZpcnN0LiBBc2sgZmlyc3QuIEFzayBmaXJzdC4gQXNrIGZpcnN0LiBBc2sgZmlyc3QuIEFzayBmaXJzdC4gQX" +
            "NrIGZpcnN0LiBBc2sgZmlyc3QuIEFzayBmaXJzdC4gQXNrIGZpcnN0LiBBc2sgZmlyc3QuIEFzayBmaXJzdC4gQXNrIGZpcnN0LiBBc2sgZmly" +
            "c3QuIEFzayBmaXJzdC4gQXNrIiwidmFsdWVzIjpbXSwid29yZHMiOnRydWV9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZS" +
            "wibmFtZSI6InN1bSIsInN1bSI6IiIsInZhbHVlIjoic2hhMjU2OjlkMmQ4OGI5NTBjYmE2ZTUwZmM0YTk2NWNhYzI0YTRhMmJjYmMzNmI3NjFh" +
            "NGUxNjE2N2I2ZWQzMWNlMGU1OTAiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9XSwiaWQiOiJoZWxkOjAxTUEwMDAwMDAwMDAwMDAwMDAwMD" +
            "AwMzAyIiwia2luZCI6ImhlbGQiLCJtYXJrIjoiIiwicHJvamVjdCI6ImV4YW1wbGUtb3BzIiwicXVlc3Rpb24iOnt9LCJzaW5jZSI6IjIwMjYt" +
            "MTItMjZUMTE6MzE6MDBaIiwidGhpbmciOiIwMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDMwMiIsInRpdGxlIjoicmVsZWFzZS13aW5kb3ciLCJ2Ij" +
            "oxfQ",
            null,
        ),
        Sealed(
            "held-write",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiX2V4YW1wbGVfYWdlbnQiLCJuYW1lIjoiY2MvMWEyYiIsInByb2dyYW0iOiIiLCJzZXNzaW9uIjoiMDFNQT" +
            "AwMDAwMDAwMDAwMDAwMDAwMDAwMDEifSwiYmxvY2tzIjp0cnVlLCJkZWNpc2lvbnMiOlt7ImFsc28iOiIiLCJuYW1lIjoicmVsZWFzZSIsIm92" +
            "ZXIiOiIiLCJwcm9vZiI6ImhhbmRzIiwidGFrZXMiOltdfSx7ImFsc28iOiIiLCJuYW1lIjoiZGlzY2FyZCIsIm92ZXIiOiIiLCJwcm9vZiI6Im" +
            "hhbmRzIiwidGFrZXMiOltdfV0sImV2aWRlbmNlIjpbeyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoib3AiLCJz" +
            "dW0iOiIiLCJ2YWx1ZSI6IndyaXRlIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6Zm" +
            "Fsc2UsIm5hbWUiOiJ0b29sIiwic3VtIjoiIiwidmFsdWUiOiJtZW1vcnlfd3JpdGUiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0" +
            "ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6Iml0ZW1fa2luZCIsInN1bSI6IiIsInZhbHVlIjoibWVtb3J5IiwidmFsdW" +
            "VzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJuYW1lIiwic3VtIjoiIiwi" +
            "dmFsdWUiOiJkZXBsb3ktZnJlZXplIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6Zm" +
            "Fsc2UsIm5hbWUiOiJtZW1vcnlfa2luZCIsInN1bSI6IiIsInZhbHVlIjoiY29uc3RyYWludCIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0s" +
            "eyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoicmVhc29ucyIsInN1bSI6IiIsInZhbHVlIjoiIiwidmFsdWVzIj" +
            "pbImFjY291bnQucmVzdHJpY3RlZCJdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6" +
            "InByb3Bvc2FsIiwic3VtIjoiIiwidmFsdWUiOiJ5ZXMiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0Ij" +
            "oiIiwiY3V0IjpmYWxzZSwibmFtZSI6ImNvbnRlbnQiLCJzdW0iOiIiLCJ2YWx1ZSI6Ik5ldmVyIGRlcGxveSBvbiBhIEZyaWRheS4iLCJ2YWx1" +
            "ZXMiOltdLCJ3b3JkcyI6dHJ1ZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoic3VtIiwic3VtIjoiIiwidm" +
            "FsdWUiOiJzaGEyNTY6MmU3NTE1ZGI2MWZmMjQyMDQzYmJhNDk1ZTFjMmI1ZTZiMjQyMGE5YWY5Y2E3NDA2NWU0MWMyNmIwNzI3OTliOCIsInZh" +
            "bHVlcyI6W10sIndvcmRzIjpmYWxzZX1dLCJpZCI6ImhlbGQ6MDFNQTAwMDAwMDAwMDAwMDAwMDAwMDAzMDEiLCJraW5kIjoiaGVsZCIsIm1hcm" +
            "siOiIiLCJwcm9qZWN0IjoiZXhhbXBsZS1vcHMiLCJxdWVzdGlvbiI6e30sInNpbmNlIjoiMjAyNi0xMi0yNlQxMTozMDowMFoiLCJ0aGluZyI6" +
            "IjAxTUEwMDAwMDAwMDAwMDAwMDAwMDAwMzAxIiwidGl0bGUiOiJkZXBsb3ktZnJlZXplIiwidiI6MX0",
            null,
        ),
        Sealed(
            "lock-declaration",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiX2V4YW1wbGVfYWdlbnQiLCJuYW1lIjoiY2MvMWEyYiIsInByb2dyYW0iOiIiLCJzZXNzaW9uIjoiMDFNQT" +
            "AwMDAwMDAwMDAwMDAwMDAwMDAwMDEifSwiYmxvY2tzIjp0cnVlLCJkZWNpc2lvbnMiOlt7ImFsc28iOiIiLCJuYW1lIjoiYXBwcm92ZSIsIm92" +
            "ZXIiOiIiLCJwcm9vZiI6ImhhbmRzIiwidGFrZXMiOltdfSx7ImFsc28iOiIiLCJuYW1lIjoiZGlzY2FyZCIsIm92ZXIiOiIiLCJwcm9vZiI6Im" +
            "hhbmRzIiwidGFrZXMiOltdfV0sImV2aWRlbmNlIjpbeyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoibG9jayIs" +
            "InN1bSI6IiIsInZhbHVlIjoicmVwbyIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOm" +
            "ZhbHNlLCJuYW1lIjoibmFtZSIsInN1bSI6IiIsInZhbHVlIjoibWFpbiIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpm" +
            "YWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoicmVmcyIsInN1bSI6IiIsInZhbHVlIjoiIiwidmFsdWVzIjpbInJlZnMvaGVhZHMvbW" +
            "FpbiJdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6InN1bSIsInN1bSI6IiIsInZh" +
            "bHVlIjoic2hhMjU2OjFiZWZlZTE5MDBmZDdlYmNiZjlmM2U2ZWVlM2E5NGIxOWZmZTY5NjAzODM0ODRhMWMzMTQ5MWY1MmNhOGU5MGEiLCJ2YW" +
            "x1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9XSwiaWQiOiJsb2NrLWRlY2xhcmF0aW9uczowMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDQwMSIsImtpbmQi" +
            "OiJsb2NrLWRlY2xhcmF0aW9ucyIsIm1hcmsiOiIiLCJwcm9qZWN0IjoiIiwicXVlc3Rpb24iOnt9LCJzaW5jZSI6IjIwMjYtMTItMjZUMTE6MT" +
            "U6MDBaIiwidGhpbmciOiIwMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDQwMSIsInRpdGxlIjoiTE9DSyBhcHAgbWFpbiIsInYiOjF9",
            null,
        ),
        Sealed(
            "lock-declaration-host",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiX2V4YW1wbGVfYWdlbnQiLCJuYW1lIjoiY2MvMWEyYiIsInByb2dyYW0iOiIiLCJzZXNzaW9uIjoiMDFNQT" +
            "AwMDAwMDAwMDAwMDAwMDAwMDAwMDEifSwiYmxvY2tzIjp0cnVlLCJkZWNpc2lvbnMiOlt7ImFsc28iOiIiLCJuYW1lIjoiYXBwcm92ZSIsIm92" +
            "ZXIiOiIiLCJwcm9vZiI6ImhhbmRzIiwidGFrZXMiOltdfSx7ImFsc28iOiIiLCJuYW1lIjoiZGlzY2FyZCIsIm92ZXIiOiIiLCJwcm9vZiI6Im" +
            "hhbmRzIiwidGFrZXMiOltdfV0sImV2aWRlbmNlIjpbeyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoibG9jayIs" +
            "InN1bSI6IiIsInZhbHVlIjoiaG9zdCIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOm" +
            "ZhbHNlLCJuYW1lIjoibmFtZSIsInN1bSI6IiIsInZhbHVlIjoiZ2F0ZSIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpm" +
            "YWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoiaG9zdCIsInN1bSI6IiIsInZhbHVlIjoiZXhhbXBsZS1zZXJ2ZXIiLCJ2YWx1ZXMiOl" +
            "tdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6InNsb3RzIiwic3VtIjoiIiwidmFs" +
            "dWUiOiIzIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJzdW" +
            "0iLCJzdW0iOiIiLCJ2YWx1ZSI6InNoYTI1Njo1ZGU4YWI2MmNlZjBmNmY3ZTA1MzJhOGNhZDM5OTJlYTAzNWI2YWE1YTViNDdlYTc0ZWNkZTYy" +
            "YTk0Y2RhODNkIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfV0sImlkIjoibG9jay1kZWNsYXJhdGlvbnM6MDFNQTAwMDAwMDAwMDAwMDAwMD" +
            "AwMDA0MDIiLCJraW5kIjoibG9jay1kZWNsYXJhdGlvbnMiLCJtYXJrIjoiIiwicHJvamVjdCI6IiIsInF1ZXN0aW9uIjp7fSwic2luY2UiOiIy" +
            "MDI2LTEyLTI2VDExOjE2OjAwWiIsInRoaW5nIjoiMDFNQTAwMDAwMDAwMDAwMDAwMDAwMDA0MDIiLCJ0aXRsZSI6IkhPU1QgZXhhbXBsZS1zZX" +
            "J2ZXIgZ2F0ZSIsInYiOjF9",
            null,
        ),
        Sealed(
            "gate",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiIiwibmFtZSI6ImNjLzFhMmIiLCJwcm9ncmFtIjoiIiwic2Vzc2lvbiI6IiJ9LCJibG9ja3MiOnRydWUsIm" +
            "RlY2lzaW9ucyI6W3siYWxzbyI6IiIsIm5hbWUiOiJjbGVhciIsIm92ZXIiOiJ0aGUgZ2F0ZSdzIG1hcmsiLCJwcm9vZiI6ImhhbmRzIiwidGFr" +
            "ZXMiOlsibm90ZSJdfV0sImV2aWRlbmNlIjpbeyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoid2hvIiwic3VtIj" +
            "oiIiwidmFsdWUiOiJvd25lciIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNl" +
            "LCJuYW1lIjoid2hhdCIsInN1bSI6IiIsInZhbHVlIjoiYXBwcm92ZSB0aGUgc3RvcmFnZSBtYWludGVuYW5jZSB3aW5kb3ciLCJ2YWx1ZXMiOl" +
            "tdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6InN0YXR1cyIsInN1bSI6IiIsInZh" +
            "bHVlIjoib3BlbiIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIj" +
            "oicGxhbiIsInN1bSI6IiIsInZhbHVlIjoic3RvcmFnZSIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQi" +
            "OiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoiaG9sZHNfY291bnQiLCJzdW0iOiIiLCJ2YWx1ZSI6IjYiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2" +
            "V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0Ijp0cnVlLCJuYW1lIjoiaG9sZHMiLCJzdW0iOiJzaGEyNTY6M2UzNzI4ZTQ2OTUwMmNl" +
            "YjEzMWZmOTY3ZDhjMzk3MjFmMDExNTg2ZDMzZGFiMDNmODcxYTE0ZWZlZGM3OTJmYSIsInZhbHVlIjoiIiwidmFsdWVzIjpbIlJlc2l6ZSB0aG" +
            "Ugdm9sdW1lIiwiTW92ZSB0aGUgYXJjaGl2ZSIsIlZlcmlmeSB0aGUgYXJjaGl2ZSIsIkRyb3AgdGhlIG9sZCB2b2x1bWUiLCJVcGRhdGUgdGhl" +
            "IHJ1bmJvb2siXSwid29yZHMiOmZhbHNlfV0sImlkIjoiZ2F0ZXM6MDFNQTAwMDAwMDAwMDAwMDAwMDAwMDAyMDEiLCJraW5kIjoiZ2F0ZXMiLC" +
            "JtYXJrIjoiYzcwZDM2MzUzYjFlIiwicHJvamVjdCI6ImV4YW1wbGUtb3BzIiwicXVlc3Rpb24iOnsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwi" +
            "Y3V0IjpmYWxzZSwibmFtZSI6InF1ZXN0aW9uIiwic3VtIjoiIiwidmFsdWUiOiJTYXR1cmRheSBuaWdodCBvciBTdW5kYXkgbW9ybmluZz8iLC" +
            "J2YWx1ZXMiOltdLCJ3b3JkcyI6dHJ1ZX0sInNpbmNlIjoiMjAyNi0xMi0yNlQxMDowMDowMFoiLCJ0aGluZyI6IjAxTUEwMDAwMDAwMDAwMDAw" +
            "MDAwMDAwMjAxIiwidGl0bGUiOiJTdG9yYWdlIG1haW50ZW5hbmNlIHdpbmRvdyIsInYiOjF9",
            null,
        ),
        Sealed(
            "gate-on-a-held-step",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiIiwibmFtZSI6ImNjLzFhMmIiLCJwcm9ncmFtIjoiIiwic2Vzc2lvbiI6IjAxTUEwMDAwMDAwMDAwMDAwMD" +
            "AwMDAwMDAxIn0sImJsb2NrcyI6dHJ1ZSwiZGVjaXNpb25zIjpbeyJhbHNvIjoiIiwibmFtZSI6ImNsZWFyIiwib3ZlciI6InRoZSBnYXRlJ3Mg" +
            "bWFyayIsInByb29mIjoiaGFuZHMiLCJ0YWtlcyI6WyJub3RlIl19XSwiZXZpZGVuY2UiOlt7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dC" +
            "I6ZmFsc2UsIm5hbWUiOiJ3aG8iLCJzdW0iOiIiLCJ2YWx1ZSI6Im93bmVyIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQi" +
            "OmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJ3aGF0Iiwic3VtIjoiIiwidmFsdWUiOiJzYXkgd2hpY2gga2V5IiwidmFsdWVzIj" +
            "pbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJzdGF0dXMiLCJzdW0iOiIiLCJ2" +
            "YWx1ZSI6ImluX3Byb2dyZXNzIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2" +
            "UsIm5hbWUiOiJjbGFpbSIsInN1bSI6IiIsInZhbHVlIjoibGl2ZSIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX1dLCJpZCI6ImdhdGVzOjAx" +
            "TUEwMDAwMDAwMDAwMDAwMDAwMDAwMjA4Iiwia2luZCI6ImdhdGVzIiwibWFyayI6IjM4NWMxMmM5MWZiZiIsInByb2plY3QiOiJleGFtcGxlLW" +
            "9wcyIsInF1ZXN0aW9uIjp7fSwic2luY2UiOiIyMDI2LTEyLTI2VDExOjAwOjAwWiIsInRoaW5nIjoiMDFNQTAwMDAwMDAwMDAwMDAwMDAwMDAy" +
            "MDgiLCJ0aXRsZSI6IlJvdGF0ZSB0aGUgYmFja3VwIGtleSIsInYiOjF9",
            null,
        ),
        Sealed(
            "step-approval",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiX2V4YW1wbGVfZGlzcGF0Y2giLCJuYW1lIjoiY3gvOWYiLCJwcm9ncmFtIjoiIiwic2Vzc2lvbiI6IiJ9LC" +
            "JibG9ja3MiOnRydWUsImRlY2lzaW9ucyI6W3siYWxzbyI6IiIsIm5hbWUiOiJhcHByb3ZlIiwib3ZlciI6InRoZSBiYXRjaCdzIGhhc2giLCJw" +
            "cm9vZiI6InBhc3NrZXkiLCJ0YWtlcyI6W119XSwiZXZpZGVuY2UiOlt7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbW" +
            "UiOiJwbGFuIiwic3VtIjoiIiwidmFsdWUiOiJzdG9yYWdlIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJh" +
            "dCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJjb250ZW50X2hhc2giLCJzdW0iOiIiLCJ2YWx1ZSI6InNoYTI1NjpkMTBlZGRhNTZlMzk5MjViMj" +
            "QwNzY3OGVmNjJjYjVmYjFkYmNkNzY4MWY4MjAxYjEzZjY1MzY2Mjc1ZDJjZGUwIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVy" +
            "ZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJib2R5Iiwic3VtIjoiIiwidmFsdWUiOiJLZWVwIDMwIGRheXMuIiwidmFsdW" +
            "VzIjpbXSwid29yZHMiOnRydWV9XSwiaWQiOiJzdGVwLWFwcHJvdmFsOjAxTUEwMDAwMDAwMDAwMDAwMDAwMDAwMjA5Iiwia2luZCI6InN0ZXAt" +
            "YXBwcm92YWwiLCJtYXJrIjoiIiwicHJvamVjdCI6ImV4YW1wbGUtb3BzIiwicXVlc3Rpb24iOnt9LCJzaW5jZSI6IjIwMjYtMTItMjZUMTE6ND" +
            "U6MDBaIiwidGhpbmciOiIwMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDIwOSIsInRpdGxlIjoiQWRkIGEgcmV0ZW50aW9uIHBvbGljeSIsInYiOjF9",
            null,
        ),
        Sealed(
            "step-approval-long-body",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiX2V4YW1wbGVfZGlzcGF0Y2giLCJuYW1lIjoiY3gvOWYiLCJwcm9ncmFtIjoiIiwic2Vzc2lvbiI6IiJ9LC" +
            "JibG9ja3MiOnRydWUsImRlY2lzaW9ucyI6W3siYWxzbyI6IiIsIm5hbWUiOiJhcHByb3ZlIiwib3ZlciI6InRoZSBiYXRjaCdzIGhhc2giLCJw" +
            "cm9vZiI6InBhc3NrZXkiLCJ0YWtlcyI6W119XSwiZXZpZGVuY2UiOlt7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbW" +
            "UiOiJwbGFuIiwic3VtIjoiIiwidmFsdWUiOiJzdG9yYWdlIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJh" +
            "dCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJkZXBlbmRzX29uIiwic3VtIjoiIiwidmFsdWUiOiIiLCJ2YWx1ZXMiOlsiMDFNQTAwMDAwMDAwMD" +
            "AwMDAwMDAwMDAyMDkiXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJjb250ZW50" +
            "X2hhc2giLCJzdW0iOiIiLCJ2YWx1ZSI6InNoYTI1NjpmMjE4ZmJiMTMyMGQ1YTYwZWU2YWUzMGNjZmM4ZTlhZmIzNTEyYTkyZDIwNDZhYmE2OT" +
            "AzZTdhN2Y5NjVjZjEyIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6dHJ1ZSwibmFt" +
            "ZSI6ImJvZHkiLCJzdW0iOiJzaGEyNTY6MDUxYTY1Njc5NDk5YmY5OWE1MTEwZDYwMDI4MWVjNTRjOWU1MTY4ODdiNTkzYmM3MWExZDNlOWYwNm" +
            "JmOGQ2NCIsInZhbHVlIjoiS2VlcCAzMCBkYXlzIG9mIGxvZ3MsIHRoZW4gZHJvcCB0aGUgcmVzdC4gS2VlcCAzMCBkYXlzIG9mIGxvZ3MsIHRo" +
            "ZW4gZHJvcCB0aGUgcmVzdC4gS2VlcCAzMCBkYXlzIG9mIGxvZ3MsIHRoZW4gZHJvcCB0aGUgcmVzdC4gS2VlcCAzMCBkYXlzIG9mIGxvZ3MsIH" +
            "RoZW4gZHJvcCB0aGUgcmVzdC4gS2VlcCAzMCBkYXlzIG9mIGxvZ3MsIHRoZW4gZHJvcCB0aGUgcmVzdC4gS2VlcCAzMCBkYXlzIG9mIGxvZ3Ms" +
            "IHRoZW4gZHJvcCB0aGUgcmVzdC4gS2VlcCAzMCBkYXlzIG9mIGxvZ3MsIHRoZW4gZHJvcCB0aGUgcmVzdC4gS2VlcCAzMCBkYXlzIG9mIGxvZ3" +
            "MsIHRoZW4gZHJvcCB0aGUgcmVzdC4gS2VlcCAzMCBkYXlzIG9mIGxvZ3MsIHRoZW4gZHJvcCB0aGUgcmVzdC4gS2VlcCAzMCBkYXlzIG9mIGxv" +
            "Z3MsIHRoZW4gZHJvcCB0aGUgcmVzdC4gS2VlcCAzMCBkYXlzIG9mIGxvZ3MsIHRoZW4gZHJvcCB0aGUgcmVzdC4gS2VlcCAzMCBkYXlzIG9mIG" +
            "xvZ3MsIHRoZW4gZHJvcCB0aGUgcmVzdC4gS2VlcCAzMCBkYXlzIG9mIGxvZ3MsIHRoZW4gZHJvcCB0aGUgcmVzdC4gS2VlcCAzMCBkYXlzIG9m" +
            "IGxvZ3MsIHRoZW4gZHJvcCB0aGUgcmVzdC4gS2VlcCAzMCBkYXlzIiwidmFsdWVzIjpbXSwid29yZHMiOnRydWV9XSwiaWQiOiJzdGVwLWFwcH" +
            "JvdmFsOjAxTUEwMDAwMDAwMDAwMDAwMDAwMDAwMjEwIiwia2luZCI6InN0ZXAtYXBwcm92YWwiLCJtYXJrIjoiIiwicHJvamVjdCI6ImV4YW1w" +
            "bGUtb3BzIiwicXVlc3Rpb24iOnt9LCJzaW5jZSI6IjIwMjYtMTItMjZUMTE6NDY6MDBaIiwidGhpbmciOiIwMU1BMDAwMDAwMDAwMDAwMDAwMD" +
            "AwMDIxMCIsInRpdGxlIjoiQXBwbHkgdGhlIHJldGVudGlvbiBwb2xpY3kiLCJ2IjoxfQ",
            null,
        ),
        Sealed(
            "warrant",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiX2V4YW1wbGVfYWdlbnQiLCJuYW1lIjoiY2MvMWEyYiIsInByb2dyYW0iOiIiLCJzZXNzaW9uIjoiMDFNQT" +
            "AwMDAwMDAwMDAwMDAwMDAwMDAwMDEifSwiYmxvY2tzIjp0cnVlLCJkZWNpc2lvbnMiOlt7ImFsc28iOiJhbiBhdHRhY2hlZCBTU0ggc2lnbmF0" +
            "dXJlIiwibmFtZSI6InNpZ24iLCJvdmVyIjoidGhlIHdhcnJhbnQncyBoYXNoIiwicHJvb2YiOiJwYXNza2V5IiwidGFrZXMiOltdfSx7ImFsc2" +
            "8iOiIiLCJuYW1lIjoiZGVjbGluZSIsIm92ZXIiOiIiLCJwcm9vZiI6ImhhbmRzIiwidGFrZXMiOltdfV0sImV2aWRlbmNlIjpbeyJhbHRlcmVk" +
            "IjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoid2FycmFudCIsInN1bSI6IiIsInZhbHVlIjoiYWN0aW9uIiwidmFsdWVzIjpbXS" +
            "wid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJjYXRhbG9nIiwic3VtIjoiIiwidmFs" +
            "dWUiOiJleGFtcGxlLWRlcGxveSIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbH" +
            "NlLCJuYW1lIjoiYWN0aW9uIiwic3VtIjoiIiwidmFsdWUiOiJkZXBsb3kiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6" +
            "ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6ImV4ZWN1dG9yIiwic3VtIjoiIiwidmFsdWUiOiJleGFtcGxlLWRlcGxveSIsInZhbH" +
            "VlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoidGllciIsInN1bSI6IiIs" +
            "InZhbHVlIjoic2lnbmVkIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IjIwMjYtMTItMjZUMTI6NT" +
            "E6MDBaIiwiY3V0IjpmYWxzZSwibmFtZSI6ImV4cGlyZXMiLCJzdW0iOiIiLCJ2YWx1ZSI6IiIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0s" +
            "eyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoid2FycmFudF9oYXNoIiwic3VtIjoiIiwidmFsdWUiOiJmNDNlYT" +
            "E0ZGU0ZGM1Y2VlNGVlODg5NzVhZDdkZWIzOWMxOTVkZjI3MTY0NGI0YjRjYTgxMzRmODgyMDUzNjZhIiwidmFsdWVzIjpbXSwid29yZHMiOmZh" +
            "bHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJtaXNzaW9uIiwic3VtIjoiIiwidmFsdWUiOiJzaGlwIH" +
            "RoZSBmaXgiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6dHJ1ZX1dLCJpZCI6IndhcnJhbnQtc2lnbmF0dXJlOjAxTUEwMDAwMDAwMDAwMDAwMDAwMDAw" +
            "MzIxIiwia2luZCI6IndhcnJhbnQtc2lnbmF0dXJlIiwibWFyayI6IiIsInByb2plY3QiOiJleGFtcGxlLW9wcyIsInF1ZXN0aW9uIjp7fSwic2" +
            "luY2UiOiIyMDI2LTEyLTI2VDExOjUxOjAwWiIsInRoaW5nIjoiMDFNQTAwMDAwMDAwMDAwMDAwMDAwMDAzMjEiLCJ0aXRsZSI6ImRlcGxveSIs" +
            "InYiOjF9",
            null,
        ),
        Sealed(
            "plan",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiIiwibmFtZSI6IiIsInByb2dyYW0iOiIiLCJzZXNzaW9uIjoiIn0sImJsb2NrcyI6dHJ1ZSwiZGVjaXNpb2" +
            "5zIjpbeyJhbHNvIjoiIiwibmFtZSI6ImFwcHJvdmUiLCJvdmVyIjoiIiwicHJvb2YiOiJub25lIiwidGFrZXMiOltdfV0sImV2aWRlbmNlIjpb" +
            "eyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoicGxhbiIsInN1bSI6IiIsInZhbHVlIjoicmF0ZS1saW1pdHMiLC" +
            "J2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6Im5vdGUiLCJzdW0i" +
            "OiIiLCJ2YWx1ZSI6IlBsYW4gcmF0ZS1saW1pdHMiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIi" +
            "wiY3V0IjpmYWxzZSwibmFtZSI6Im9wZW5pbmciLCJzdW0iOiIiLCJ2YWx1ZSI6IkxpbWl0IGVhY2gga2V5IHRvIDYwIHJlcXVlc3RzIGEgbWlu" +
            "dXRlLiIsInZhbHVlcyI6W10sIndvcmRzIjp0cnVlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJzdW0iLC" +
            "JzdW0iOiIiLCJ2YWx1ZSI6IjhiNjM1M2M4YzhjMjEwYzdmMjA2MWY4OGEzODNlMjJmNjZiZjJhYzU2ZjgyNzAwMWE1NGZjNjhkMzJjZGJlODYi" +
            "LCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9XSwiaWQiOiJwbGFuLWFwcHJvdmFsOjAxTUEwMDAwMDAwMDAwMDAwMDAwMDAwMzExIiwia2luZC" +
            "I6InBsYW4tYXBwcm92YWwiLCJtYXJrIjoiIiwicHJvamVjdCI6ImV4YW1wbGUtb3BzIiwicXVlc3Rpb24iOnt9LCJzaW5jZSI6IjIwMjYtMTIt" +
            "MjZUMTE6MTA6MDBaIiwidGhpbmciOiIwMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDMxMSIsInRpdGxlIjoicGxhbjpyYXRlLWxpbWl0cyIsInYiOj" +
            "F9",
            null,
        ),
        Sealed(
            "claim-lapsed",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiIiwibmFtZSI6ImNjLzFhMmIiLCJwcm9ncmFtIjoiIiwic2Vzc2lvbiI6IjAxTUEwMDAwMDAwMDAwMDAwMD" +
            "AwMDAwMDAxIn0sImJsb2NrcyI6dHJ1ZSwiZGVjaXNpb25zIjpbeyJhbHNvIjoiIiwibmFtZSI6InJlbGVhc2UiLCJvdmVyIjoiIiwicHJvb2Yi" +
            "OiJub25lIiwidGFrZXMiOltdfV0sImV2aWRlbmNlIjpbeyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoicGxhbi" +
            "IsInN1bSI6IiIsInZhbHVlIjoic3RvcmFnZSIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIyMDI2" +
            "LTEyLTI2VDA3OjAwOjAwWiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJjcmVhdGVkIiwic3VtIjoiIiwidmFsdWUiOiIiLCJ2YWx1ZXMiOltdLCJ3b3" +
            "JkcyI6ZmFsc2V9XSwiaWQiOiJjbGFpbXMtbGFwc2VkOjAxTUEwMDAwMDAwMDAwMDAwMDAwMDAwMjExIiwia2luZCI6ImNsYWltcy1sYXBzZWQi" +
            "LCJtYXJrIjoiIiwicHJvamVjdCI6ImV4YW1wbGUtb3BzIiwicXVlc3Rpb24iOnt9LCJzaW5jZSI6IjIwMjYtMTItMjZUMTE6NTQ6MDBaIiwidG" +
            "hpbmciOiIwMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDIxMSIsInRpdGxlIjoiVHVuZSB0aGUgaW5kZXgiLCJ2IjoxfQ",
            null,
        ),
        Sealed(
            "claim-unclaimed",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiIiwibmFtZSI6IiIsInByb2dyYW0iOiIiLCJzZXNzaW9uIjoiIn0sImJsb2NrcyI6dHJ1ZSwiZGVjaXNpb2" +
            "5zIjpbeyJhbHNvIjoiIiwibmFtZSI6InJlbGVhc2UiLCJvdmVyIjoiIiwicHJvb2YiOiJub25lIiwidGFrZXMiOltdfV0sImV2aWRlbmNlIjpb" +
            "eyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIyMDI2LTEyLTI2VDA1OjIwOjAwWiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJjcmVhdGVkIiwic3VtIjoiIi" +
            "widmFsdWUiOiIiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9XSwiaWQiOiJjbGFpbXMtdW5jbGFpbWVkOjAxTUEwMDAwMDAwMDAwMDAwMDAw" +
            "MDAwMjEyIiwia2luZCI6ImNsYWltcy11bmNsYWltZWQiLCJtYXJrIjoiIiwicHJvamVjdCI6ImV4YW1wbGUtb3BzIiwicXVlc3Rpb24iOnt9LC" +
            "JzaW5jZSI6IjIwMjYtMTItMjZUMDU6MjA6MDBaIiwidGhpbmciOiIwMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDIxMiIsInRpdGxlIjoiV3JpdGUg" +
            "dGhlIHJ1bmJvb2siLCJ2IjoxfQ",
            null,
        ),
        Sealed(
            "conversation-converse",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiIiwibmFtZSI6ImNjLzFhMmIiLCJwcm9ncmFtIjoiIiwic2Vzc2lvbiI6IjAxTUEwMDAwMDAwMDAwMDAwMD" +
            "AwMDAwMDAxIn0sImJsb2NrcyI6dHJ1ZSwiZGVjaXNpb25zIjpbeyJhbHNvIjoiIiwibmFtZSI6Im9wZW4iLCJvdmVyIjoidGhlIGhhc2ggb2Yg" +
            "dGhlIGNob2ljZXMgbWFkZSIsInByb29mIjoicGFzc2tleSIsInRha2VzIjpbImNvdW50ZXJwYXJ0IiwiZHVyYXRpb24iLCJyZWxlYXNlIl19LH" +
            "siYWxzbyI6IiIsIm5hbWUiOiJkZW55Iiwib3ZlciI6IiIsInByb29mIjoiaGFuZHMiLCJ0YWtlcyI6W119XSwiZXZpZGVuY2UiOlt7ImFsdGVy" +
            "ZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJwcm9qZWN0Iiwic3VtIjoiIiwidmFsdWUiOiJleGFtcGxlLWxlZ2FsIiwidm" +
            "FsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJyZXF1ZXN0ZXJfaG9t" +
            "ZSIsInN1bSI6IiIsInZhbHVlIjoiZXhhbXBsZS1vcHMiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0Ij" +
            "oiIiwiY3V0IjpmYWxzZSwibmFtZSI6ImR1cmF0aW9uIiwic3VtIjoiIiwidmFsdWUiOiIxaCIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0s" +
            "eyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoicmVhY2giLCJzdW0iOiIiLCJ2YWx1ZSI6ImNvbnZlcnNlIiwidm" +
            "FsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IjIwMjYtMTItMjZUMTI6MDk6MDBaIiwiY3V0IjpmYWxzZSwi" +
            "bmFtZSI6ImV4cGlyZXMiLCJzdW0iOiIiLCJ2YWx1ZSI6IiIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYX" +
            "QiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoicmVhc29uIiwic3VtIjoiIiwidmFsdWUiOiJTZXR0bGUgdGhlIHdvcmRpbmcgdG9nZXRoZXIuIiwi" +
            "dmFsdWVzIjpbXSwid29yZHMiOnRydWV9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6InN1bSIsInN1bSI6Ii" +
            "IsInZhbHVlIjoic2hhMjU2OjYxNmJjYzkwZWQ1MDk4NjUxYmRiOTFmYTNlZmQ0OTc1NGQzMTA4NGIxMjViN2Y3NmY4MDgyNzJhN2M4MGZjZTMi" +
            "LCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9XSwiaWQiOiJib2FyZC1jb252ZXJzYXRpb246MDFNQTAwMDAwMDAwMDAwMDAwMDAwMDA0MTIiLC" +
            "JraW5kIjoiYm9hcmQtY29udmVyc2F0aW9uIiwibWFyayI6IiIsInByb2plY3QiOiJleGFtcGxlLWxlZ2FsIiwicXVlc3Rpb24iOnt9LCJzaW5j" +
            "ZSI6IjIwMjYtMTItMjZUMTE6NTk6MDBaIiwidGhpbmciOiIwMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDQxMiIsInRpdGxlIjoiZXhhbXBsZS1sZW" +
            "dhbCIsInYiOjF9",
            null,
        ),
        Sealed(
            "conversation",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiIiwibmFtZSI6ImNjLzFhMmIiLCJwcm9ncmFtIjoiIiwic2Vzc2lvbiI6IjAxTUEwMDAwMDAwMDAwMDAwMD" +
            "AwMDAwMDAxIn0sImJsb2NrcyI6dHJ1ZSwiZGVjaXNpb25zIjpbeyJhbHNvIjoiIiwibmFtZSI6Im9wZW4iLCJvdmVyIjoidGhlIGhhc2ggb2Yg" +
            "dGhlIGNob2ljZXMgbWFkZSIsInByb29mIjoicGFzc2tleSIsInRha2VzIjpbImNvdW50ZXJwYXJ0IiwiZHVyYXRpb24iLCJyZWxlYXNlIl19LH" +
            "siYWxzbyI6IiIsIm5hbWUiOiJkZW55Iiwib3ZlciI6IiIsInByb29mIjoiaGFuZHMiLCJ0YWtlcyI6W119XSwiZXZpZGVuY2UiOlt7ImFsdGVy" +
            "ZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJwcm9qZWN0Iiwic3VtIjoiIiwidmFsdWUiOiJleGFtcGxlLWZpbmFuY2UiLC" +
            "J2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6InJlcXVlc3Rlcl9o" +
            "b21lIiwic3VtIjoiIiwidmFsdWUiOiJleGFtcGxlLW9wcyIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYX" +
            "QiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoiZHVyYXRpb24iLCJzdW0iOiIiLCJ2YWx1ZSI6IjJoIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNl" +
            "fSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJzdWdnZXN0ZWQiLCJzdW0iOiIiLCJ2YWx1ZSI6IjAxTUEwMD" +
            "AwMDAwMDAwMDAwMDAwMDAwMDAyIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFs" +
            "c2UsIm5hbWUiOiJzdWdnZXN0ZWRfbmFtZSIsInN1bSI6IiIsInZhbHVlIjoiY2MvM2M0ZCIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0sey" +
            "JhbHRlcmVkIjpmYWxzZSwiYXQiOiIyMDI2LTEyLTI2VDEyOjA5OjAwWiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJleHBpcmVzIiwic3VtIjoiIiwi" +
            "dmFsdWUiOiIiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6In" +
            "JlYXNvbiIsInN1bSI6IiIsInZhbHVlIjoiQXNrIGZpbmFuY2Ugd2hpY2ggbGVkZ2VyIGlzIGZpbmFsLiIsInZhbHVlcyI6W10sIndvcmRzIjp0" +
            "cnVlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJzdW0iLCJzdW0iOiIiLCJ2YWx1ZSI6InNoYTI1NjozNm" +
            "I0YzQ1OTIyMGZlNDA3ZGQwYTFiZWFjMzI0N2U3ZWNkODIwZTUwOWJiZmVmNzNjMDUxYzIwNzVhNTE1NTNhIiwidmFsdWVzIjpbXSwid29yZHMi" +
            "OmZhbHNlfV0sImlkIjoiYm9hcmQtY29udmVyc2F0aW9uOjAxTUEwMDAwMDAwMDAwMDAwMDAwMDAwNDExIiwia2luZCI6ImJvYXJkLWNvbnZlcn" +
            "NhdGlvbiIsIm1hcmsiOiIiLCJwcm9qZWN0IjoiZXhhbXBsZS1maW5hbmNlIiwicXVlc3Rpb24iOnt9LCJzaW5jZSI6IjIwMjYtMTItMjZUMTE6" +
            "NTk6MDBaIiwidGhpbmciOiIwMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDQxMSIsInRpdGxlIjoiZXhhbXBsZS1maW5hbmNlIiwidiI6MX0",
            null,
        ),
        Sealed(
            "key-device",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiIiwibmFtZSI6IiIsInByb2dyYW0iOiIiLCJzZXNzaW9uIjoiIn0sImJsb2NrcyI6dHJ1ZSwiZGVjaXNpb2" +
            "5zIjpbeyJhbHNvIjoiIiwibmFtZSI6ImFwcHJvdmUiLCJvdmVyIjoiIiwicHJvb2YiOiJwYXNza2V5IiwidGFrZXMiOltdfSx7ImFsc28iOiIi" +
            "LCJuYW1lIjoiZGVueSIsIm92ZXIiOiIiLCJwcm9vZiI6ImhhbmRzIiwidGFrZXMiOltdfV0sImV2aWRlbmNlIjpbeyJhbHRlcmVkIjpmYWxzZS" +
            "wiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoiZGV2aWNlIiwic3VtIjoiIiwidmFsdWUiOiJrZXkiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFs" +
            "c2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6Im5hbWUiLCJzdW0iOiIiLCJ2YWx1ZSI6ImV4YW1wbGUta2" +
            "V5LWRldmljZSIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoi" +
            "ZmluZ2VycHJpbnQiLCJzdW0iOiIiLCJ2YWx1ZSI6IlJIQUotOVBFMy1DTVpNLVhIVEIiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYW" +
            "x0ZXJlZCI6ZmFsc2UsImF0IjoiMjAyNi0xMi0yNlQxMjowODowMFoiLCJjdXQiOmZhbHNlLCJuYW1lIjoiZXhwaXJlcyIsInN1bSI6IiIsInZh" +
            "bHVlIjoiIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfV0sImlkIjoiZGV2aWNlLXBhaXJpbmc6MDFNQTAwMDAwMDAwMDAwMDAwMDAwMDA0Mj" +
            "IiLCJraW5kIjoiZGV2aWNlLXBhaXJpbmciLCJtYXJrIjoiIiwicHJvamVjdCI6IiIsInF1ZXN0aW9uIjp7fSwic2luY2UiOiIyMDI2LTEyLTI2" +
            "VDExOjU4OjAwWiIsInRoaW5nIjoiMDFNQTAwMDAwMDAwMDAwMDAwMDAwMDA0MjIiLCJ0aXRsZSI6ImV4YW1wbGUta2V5LWRldmljZSIsInYiOj" +
            "F9",
            null,
        ),
        Sealed(
            "relay",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiIiwibmFtZSI6IiIsInByb2dyYW0iOiIiLCJzZXNzaW9uIjoiIn0sImJsb2NrcyI6dHJ1ZSwiZGVjaXNpb2" +
            "5zIjpbeyJhbHNvIjoiIiwibmFtZSI6ImFwcHJvdmUiLCJvdmVyIjoiIiwicHJvb2YiOiJwYXNza2V5IiwidGFrZXMiOltdfSx7ImFsc28iOiIi" +
            "LCJuYW1lIjoiZGVueSIsIm92ZXIiOiIiLCJwcm9vZiI6ImhhbmRzIiwidGFrZXMiOltdfV0sImV2aWRlbmNlIjpbeyJhbHRlcmVkIjpmYWxzZS" +
            "wiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoiZGV2aWNlIiwic3VtIjoiIiwidmFsdWUiOiJyZWxheSIsInZhbHVlcyI6W10sIndvcmRzIjpm" +
            "YWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoibmFtZSIsInN1bSI6IiIsInZhbHVlIjoiZXhhbXBsZS" +
            "1yZWxheSIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoiZmlu" +
            "Z2VycHJpbnQiLCJzdW0iOiIiLCJ2YWx1ZSI6IjVGOFYtUDMyNC1OMkJXLTYyS1QiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZX" +
            "JlZCI6ZmFsc2UsImF0IjoiMjAyNi0xMi0yNlQxMjowODowMFoiLCJjdXQiOmZhbHNlLCJuYW1lIjoiZXhwaXJlcyIsInN1bSI6IiIsInZhbHVl" +
            "IjoiIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfV0sImlkIjoiZGV2aWNlLXBhaXJpbmc6MDFNQTAwMDAwMDAwMDAwMDAwMDAwMDA0MjEiLC" +
            "JraW5kIjoiZGV2aWNlLXBhaXJpbmciLCJtYXJrIjoiIiwicHJvamVjdCI6IiIsInF1ZXN0aW9uIjp7fSwic2luY2UiOiIyMDI2LTEyLTI2VDEx" +
            "OjU4OjAwWiIsInRoaW5nIjoiMDFNQTAwMDAwMDAwMDAwMDAwMDAwMDA0MjEiLCJ0aXRsZSI6ImV4YW1wbGUtcmVsYXkiLCJ2IjoxfQ",
            null,
        ),
        Sealed(
            "relay-in-place",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiIiwibmFtZSI6IiIsInByb2dyYW0iOiIiLCJzZXNzaW9uIjoiIn0sImJsb2NrcyI6dHJ1ZSwiZGVjaXNpb2" +
            "5zIjpbeyJhbHNvIjoiIiwibmFtZSI6ImFwcHJvdmUiLCJvdmVyIjoiIiwicHJvb2YiOiJwYXNza2V5IiwidGFrZXMiOltdfSx7ImFsc28iOiIi" +
            "LCJuYW1lIjoiZGVueSIsIm92ZXIiOiIiLCJwcm9vZiI6ImhhbmRzIiwidGFrZXMiOltdfV0sImV2aWRlbmNlIjpbeyJhbHRlcmVkIjpmYWxzZS" +
            "wiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoiZGV2aWNlIiwic3VtIjoiIiwidmFsdWUiOiJyZWxheSIsInZhbHVlcyI6W10sIndvcmRzIjpm" +
            "YWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoibmFtZSIsInN1bSI6IiIsInZhbHVlIjoiZXhhbXBsZS" +
            "1yZWxheS1pbi1wbGFjZSIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJu" +
            "YW1lIjoiZmluZ2VycHJpbnQiLCJzdW0iOiIiLCJ2YWx1ZSI6Ijc5NDEtQUZRRC1QUERNLVczTkgiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2" +
            "V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6ImluX3BsYWNlIiwic3VtIjoiIiwidmFsdWUiOiJ5ZXMiLCJ2" +
            "YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9XSwiaWQiOiJkZXZpY2UtcGFpcmluZzowMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDQyMyIsImtpbmQiOi" +
            "JkZXZpY2UtcGFpcmluZyIsIm1hcmsiOiIiLCJwcm9qZWN0IjoiIiwicXVlc3Rpb24iOnt9LCJzaW5jZSI6IjIwMjYtMTItMjZUMTE6NTg6MDBa" +
            "IiwidGhpbmciOiIwMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDQyMyIsInRpdGxlIjoiZXhhbXBsZS1yZWxheS1pbi1wbGFjZSIsInYiOjF9",
            null,
        ),
        Sealed(
            "mishaps",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiIiwibmFtZSI6IiIsInByb2dyYW0iOiIiLCJzZXNzaW9uIjoiIn0sImJsb2NrcyI6ZmFsc2UsImRlY2lzaW" +
            "9ucyI6W3siYWxzbyI6IiIsIm5hbWUiOiJtYXJrLXJldmlld2VkIiwib3ZlciI6IiIsInByb29mIjoiaGFuZHMiLCJ0YWtlcyI6W119XSwiZXZp" +
            "ZGVuY2UiOlt7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJjb3VudCIsInN1bSI6IiIsInZhbHVlIjoiMiIsIn" +
            "ZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIyMDI2LTEyLTI1VDEyOjAwOjAwWiIsImN1dCI6ZmFsc2Us" +
            "Im5hbWUiOiJyZXZpZXdlZCIsInN1bSI6IiIsInZhbHVlIjoiIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfV0sImlkIjoibWlzaGFwczpyZX" +
            "ZpZXciLCJraW5kIjoibWlzaGFwcyIsIm1hcmsiOiIiLCJwcm9qZWN0IjoiIiwicXVlc3Rpb24iOnt9LCJzaW5jZSI6IjIwMjYtMTItMjVUMTI6" +
            "MDA6MDBaIiwidGhpbmciOiJyZXZpZXciLCJ0aXRsZSI6IiIsInYiOjF9",
            null,
        ),
        Sealed(
            "proposals",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiIiwibmFtZSI6IiIsInByb2dyYW0iOiIiLCJzZXNzaW9uIjoiIn0sImJsb2NrcyI6ZmFsc2UsImRlY2lzaW" +
            "9ucyI6W3siYWxzbyI6IiIsIm5hbWUiOiJhcHBseSIsIm92ZXIiOiIiLCJwcm9vZiI6Im5vbmUiLCJ0YWtlcyI6W119LHsiYWxzbyI6IiIsIm5h" +
            "bWUiOiJkaXNtaXNzIiwib3ZlciI6IiIsInByb29mIjoibm9uZSIsInRha2VzIjpbXX1dLCJldmlkZW5jZSI6W3siYWx0ZXJlZCI6ZmFsc2UsIm" +
            "F0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6ImNvdW50Iiwic3VtIjoiIiwidmFsdWUiOiIzIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfV0s" +
            "ImlkIjoicHJvcG9zYWxzOnJldmlldyIsImtpbmQiOiJwcm9wb3NhbHMiLCJtYXJrIjoiIiwicHJvamVjdCI6IiIsInF1ZXN0aW9uIjp7fSwic2" +
            "luY2UiOiIiLCJ0aGluZyI6InJldmlldyIsInRpdGxlIjoiIiwidiI6MX0",
            null,
        ),
        Sealed(
            "access-grant-without-peer-auth",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiIiwibmFtZSI6ImNjLzVlNmYiLCJwcm9ncmFtIjoiL29wdC9jbGF1ZGUvdmVyc2lvbnMvMi4xLjMxOSIsIn" +
            "Nlc3Npb24iOiIwMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDAwMyJ9LCJibG9ja3MiOnRydWUsImRlY2lzaW9ucyI6W3siYWxzbyI6IiIsIm5hbWUi" +
            "OiJhcHByb3ZlIiwib3ZlciI6IiIsInByb29mIjoibm9uZSIsInRha2VzIjpbImR1cmF0aW9uIiwiYWNjZXNzIl19LHsiYWxzbyI6IiIsIm5hbW" +
            "UiOiJkZW55Iiwib3ZlciI6IiIsInByb29mIjoiaGFuZHMiLCJ0YWtlcyI6W119XSwiZXZpZGVuY2UiOlt7ImFsdGVyZWQiOmZhbHNlLCJhdCI6" +
            "IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJyZXF1ZXN0Iiwic3VtIjoiIiwidmFsdWUiOiJncmFudCIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX" +
            "0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoicHJvamVjdCIsInN1bSI6IiIsInZhbHVlIjoiZXhhbXBsZS1m" +
            "aW5hbmNlIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJmcm" +
            "9tX3Byb2plY3QiLCJzdW0iOiIiLCJ2YWx1ZSI6ImV4YW1wbGUtbGVnYWwiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6" +
            "ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6ImFjY2VzcyIsInN1bSI6IiIsInZhbHVlIjoid3JpdGUiLCJ2YWx1ZXMiOltdLCJ3b3" +
            "JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6ImxlYXNlIiwic3VtIjoiIiwidmFsdWUiOiI4" +
            "aDBtMHMiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6InJlcG" +
            "8iLCJzdW0iOiIiLCJ2YWx1ZSI6ImxlZ2FsIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1" +
            "dCI6ZmFsc2UsIm5hbWUiOiJtb2RlbCIsInN1bSI6IiIsInZhbHVlIjoiZXhhbXBsZS1tb2RlbCIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX" +
            "0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIyMDI2LTEyLTI2VDEyOjEyOjAwWiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJleHBpcmVzIiwic3VtIjoi" +
            "IiwidmFsdWUiOiIiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZS" +
            "I6InJlYXNvbiIsInN1bSI6IiIsInZhbHVlIjoiQ29weSB0aGUgY29udHJhY3QgbnVtYmVycyBpbnRvIHRoZSBsZWRnZXIuIiwidmFsdWVzIjpb" +
            "XSwid29yZHMiOnRydWV9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6InN1bSIsInN1bSI6IiIsInZhbHVlIj" +
            "oic2hhMjU2OjI4NGY4NjY4NzVmNjExNjRhYWFiMmE2YTQ0NWM3ZWFiYmUyYTg0NWExYWFmZDY5ZWI1ODBmNjgwMmI0OWZlYzciLCJ2YWx1ZXMi" +
            "OltdLCJ3b3JkcyI6ZmFsc2V9XSwiaWQiOiJhY2Nlc3M6MDFNQTAwMDAwMDAwMDAwMDAwMDAwMDAxMDQiLCJraW5kIjoiYWNjZXNzIiwibWFyay" +
            "I6IiIsInByb2plY3QiOiJleGFtcGxlLWZpbmFuY2UiLCJxdWVzdGlvbiI6e30sInNpbmNlIjoiMjAyNi0xMi0yNlQxMTo1NzowMFoiLCJ0aGlu" +
            "ZyI6IjAxTUEwMDAwMDAwMDAwMDAwMDAwMDAwMTA0IiwidGl0bGUiOiJleGFtcGxlLWZpbmFuY2UiLCJ2IjoxfQ",
            null,
        ),
        Sealed(
            "access-grant-read-only-without-peer-auth",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiIiwibmFtZSI6ImNjLzFhMmIiLCJwcm9ncmFtIjoiL29wdC9jbGF1ZGUvdmVyc2lvbnMvMi4xLjMxOSIsIn" +
            "Nlc3Npb24iOiIwMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDAwMSJ9LCJibG9ja3MiOnRydWUsImRlY2lzaW9ucyI6W3siYWxzbyI6IiIsIm5hbWUi" +
            "OiJhcHByb3ZlIiwib3ZlciI6IiIsInByb29mIjoibm9uZSIsInRha2VzIjpbImR1cmF0aW9uIiwiYWNjZXNzIl19LHsiYWxzbyI6IiIsIm5hbW" +
            "UiOiJkZW55Iiwib3ZlciI6IiIsInByb29mIjoiaGFuZHMiLCJ0YWtlcyI6W119XSwiZXZpZGVuY2UiOlt7ImFsdGVyZWQiOmZhbHNlLCJhdCI6" +
            "IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJyZXF1ZXN0Iiwic3VtIjoiIiwidmFsdWUiOiJncmFudCIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX" +
            "0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoicHJvamVjdCIsInN1bSI6IiIsInZhbHVlIjoiZXhhbXBsZS1s" +
            "ZWdhbCIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoiZnJvbV" +
            "9wcm9qZWN0Iiwic3VtIjoiIiwidmFsdWUiOiJleGFtcGxlLW9wcyIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxz" +
            "ZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoiYWNjZXNzIiwic3VtIjoiIiwidmFsdWUiOiJyZWFkIiwidmFsdWVzIjpbXSwid29yZHMiOm" +
            "ZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJsZWFzZSIsInN1bSI6IiIsInZhbHVlIjoiOGgwbTBz" +
            "IiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJtb2RlbCIsIn" +
            "N1bSI6IiIsInZhbHVlIjoiZXhhbXBsZS1tb2RlbCIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIy" +
            "MDI2LTEyLTI2VDEyOjEzOjAwWiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJleHBpcmVzIiwic3VtIjoiIiwidmFsdWUiOiIiLCJ2YWx1ZXMiOltdLC" +
            "J3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6InJlYXNvbiIsInN1bSI6IiIsInZhbHVl" +
            "IjoiUmVhZCB0aGUgcmV0ZW50aW9uIHJ1bGVzLiIsInZhbHVlcyI6W10sIndvcmRzIjp0cnVlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsIm" +
            "N1dCI6ZmFsc2UsIm5hbWUiOiJzdW0iLCJzdW0iOiIiLCJ2YWx1ZSI6InNoYTI1NjoxMGRlODI5NzRjZjA4NDdjNzEyNWI5MDUxOGRhZGE3NzM3" +
            "YjIzZGJhYzQ2YzEwOThmNjJjMTdjZTYwZGQxYjY4IiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfV0sImlkIjoiYWNjZXNzOjAxTUEwMDAwMD" +
            "AwMDAwMDAwMDAwMDAwMTA1Iiwia2luZCI6ImFjY2VzcyIsIm1hcmsiOiIiLCJwcm9qZWN0IjoiZXhhbXBsZS1sZWdhbCIsInF1ZXN0aW9uIjp7" +
            "fSwic2luY2UiOiIyMDI2LTEyLTI2VDExOjU4OjAwWiIsInRoaW5nIjoiMDFNQTAwMDAwMDAwMDAwMDAwMDAwMDAxMDUiLCJ0aXRsZSI6ImV4YW" +
            "1wbGUtbGVnYWwiLCJ2IjoxfQ",
            null,
        ),
        Sealed(
            "access-move-without-peer-auth",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiIiwibmFtZSI6ImNjLzFhMmIiLCJwcm9ncmFtIjoiL29wdC9jbGF1ZGUvdmVyc2lvbnMvMi4xLjMxOSIsIn" +
            "Nlc3Npb24iOiIwMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDAwMSJ9LCJibG9ja3MiOnRydWUsImRlY2lzaW9ucyI6W3siYWxzbyI6IiIsIm5hbWUi" +
            "OiJhcHByb3ZlIiwib3ZlciI6IiIsInByb29mIjoibm9uZSIsInRha2VzIjpbImR1cmF0aW9uIiwiYWNjZXNzIl19LHsiYWxzbyI6IiIsIm5hbW" +
            "UiOiJkZW55Iiwib3ZlciI6IiIsInByb29mIjoiaGFuZHMiLCJ0YWtlcyI6W119XSwiZXZpZGVuY2UiOlt7ImFsdGVyZWQiOmZhbHNlLCJhdCI6" +
            "IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJyZXF1ZXN0Iiwic3VtIjoiIiwidmFsdWUiOiJtb3ZlIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfS" +
            "x7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJwcm9qZWN0Iiwic3VtIjoiIiwidmFsdWUiOiJleGFtcGxlLXZh" +
            "dWx0IiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJsZWFzZS" +
            "IsInN1bSI6IiIsInZhbHVlIjoiOGgwbTBzIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1" +
            "dCI6ZmFsc2UsIm5hbWUiOiJtb2RlbCIsInN1bSI6IiIsInZhbHVlIjoiZXhhbXBsZS1tb2RlbCIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX" +
            "0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIyMDI2LTEyLTI2VDEyOjEzOjAwWiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJleHBpcmVzIiwic3VtIjoi" +
            "IiwidmFsdWUiOiIiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZS" +
            "I6InJlYXNvbiIsInN1bSI6IiIsInZhbHVlIjoiV29yayBvbiB0aGUga2V5IGNlcmVtb255IGZyb20gaGVyZSBvbi4iLCJ2YWx1ZXMiOltdLCJ3" +
            "b3JkcyI6dHJ1ZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoic3VtIiwic3VtIjoiIiwidmFsdWUiOiJzaG" +
            "EyNTY6NjFmYjQyMjdhYWY5NzYyNTkyMGZmMTMzYTU2OTg4NGQxZDE0OTAzZGM3Mzk4OWI2NWM2ZWY1YmVlOTBiYzBjOSIsInZhbHVlcyI6W10s" +
            "IndvcmRzIjpmYWxzZX1dLCJpZCI6ImFjY2VzczowMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDEwNiIsImtpbmQiOiJhY2Nlc3MiLCJtYXJrIjoiIi" +
            "wicHJvamVjdCI6ImV4YW1wbGUtdmF1bHQiLCJxdWVzdGlvbiI6e30sInNpbmNlIjoiMjAyNi0xMi0yNlQxMTo1ODowMFoiLCJ0aGluZyI6IjAx" +
            "TUEwMDAwMDAwMDAwMDAwMDAwMDAwMTA2IiwidGl0bGUiOiJleGFtcGxlLXZhdWx0IiwidiI6MX0",
            null,
        ),
        Sealed(
            "access-tab-without-peer-auth",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiX2V4YW1wbGVfYWdlbnQiLCJuYW1lIjoiY2MvMWEyYiIsInByb2dyYW0iOiIvb3B0L2NsYXVkZS92ZXJzaW" +
            "9ucy8yLjEuMzE5Iiwic2Vzc2lvbiI6IjAxTUEwMDAwMDAwMDAwMDAwMDAwMDAwMDAxIn0sImJsb2NrcyI6dHJ1ZSwiZGVjaXNpb25zIjpbeyJh" +
            "bHNvIjoiIiwibmFtZSI6ImFwcHJvdmUiLCJvdmVyIjoiIiwicHJvb2YiOiJub25lIiwidGFrZXMiOlsiZHVyYXRpb24iLCJhY2Nlc3MiXX0sey" +
            "JhbHNvIjoiIiwibmFtZSI6ImRlbnkiLCJvdmVyIjoiIiwicHJvb2YiOiJoYW5kcyIsInRha2VzIjpbXX1dLCJldmlkZW5jZSI6W3siYWx0ZXJl" +
            "ZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6InJlcXVlc3QiLCJzdW0iOiIiLCJ2YWx1ZSI6ImdyYW50IiwidmFsdWVzIjpbXS" +
            "wid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJwcm9qZWN0Iiwic3VtIjoiIiwidmFs" +
            "dWUiOiJleGFtcGxlLWxlZ2FsIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2" +
            "UsIm5hbWUiOiJmcm9tX3Byb2plY3QiLCJzdW0iOiIiLCJ2YWx1ZSI6ImV4YW1wbGUtb3BzIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7" +
            "ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJhY2Nlc3MiLCJzdW0iOiIiLCJ2YWx1ZSI6IndyaXRlIiwidmFsdW" +
            "VzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJsZWFzZSIsInN1bSI6IiIs" +
            "InZhbHVlIjoiOGgwbTBzIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm" +
            "5hbWUiOiJyZXBvIiwic3VtIjoiIiwidmFsdWUiOiJvcHMiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0" +
            "IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6Im1vZGVsIiwic3VtIjoiIiwidmFsdWUiOiJleGFtcGxlLW1vZGVsIiwidmFsdWVzIjpbXSwid29yZH" +
            "MiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IjIwMjYtMTItMjZUMTI6MTQ6MDBaIiwiY3V0IjpmYWxzZSwibmFtZSI6ImV4cGlyZXMi" +
            "LCJzdW0iOiIiLCJ2YWx1ZSI6IiIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbH" +
            "NlLCJuYW1lIjoicmVhc29uIiwic3VtIjoiIiwidmFsdWUiOiJGaWxlIHRoZSBhdWRpdCdzIG9wZW4gcG9pbnRzLiIsInZhbHVlcyI6W10sIndv" +
            "cmRzIjp0cnVlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJzdW0iLCJzdW0iOiIiLCJ2YWx1ZSI6InNoYT" +
            "I1NjozZmYwNWEzMmMwYzEwOTJkOTQ5ZTRjNDhkM2ZhMWZhMmFiMjdiMDZhODE5NjcyZGMyZTM3OTc2OTk1OGY0MDkxIiwidmFsdWVzIjpbXSwi" +
            "d29yZHMiOmZhbHNlfV0sImlkIjoiYWNjZXNzOjAxTUEwMDAwMDAwMDAwMDAwMDAwMDAwMTA3Iiwia2luZCI6ImFjY2VzcyIsIm1hcmsiOiIiLC" +
            "Jwcm9qZWN0IjoiZXhhbXBsZS1sZWdhbCIsInF1ZXN0aW9uIjp7fSwic2luY2UiOiIyMDI2LTEyLTI2VDExOjU5OjAwWiIsInRoaW5nIjoiMDFN" +
            "QTAwMDAwMDAwMDAwMDAwMDAwMDAxMDciLCJ0aXRsZSI6ImV4YW1wbGUtbGVnYWwiLCJ2IjoxfQ",
            null,
        ),
        Sealed(
            "step-approval-without-peer-auth",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiX2V4YW1wbGVfZGlzcGF0Y2giLCJuYW1lIjoiY3gvOWYiLCJwcm9ncmFtIjoiIiwic2Vzc2lvbiI6IiJ9LC" +
            "JibG9ja3MiOnRydWUsImRlY2lzaW9ucyI6W3siYWxzbyI6IiIsIm5hbWUiOiJhcHByb3ZlIiwib3ZlciI6InRoZSB0YXNrJ3MgY29udGVudCBo" +
            "YXNoIiwicHJvb2YiOiJoYW5kcyIsInRha2VzIjpbImNvbmZpcm0iXX1dLCJldmlkZW5jZSI6W3siYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3" +
            "V0IjpmYWxzZSwibmFtZSI6InBsYW4iLCJzdW0iOiIiLCJ2YWx1ZSI6InN0b3JhZ2UiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0" +
            "ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6ImNvbnRlbnRfaGFzaCIsInN1bSI6IiIsInZhbHVlIjoic2hhMjU2OmQxMG" +
            "VkZGE1NmUzOTkyNWIyNDA3Njc4ZWY2MmNiNWZiMWRiY2Q3NjgxZjgyMDFiMTNmNjUzNjYyNzVkMmNkZTAiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6" +
            "ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6ImJvZHkiLCJzdW0iOiIiLCJ2YWx1ZSI6IktlZXAgMz" +
            "AgZGF5cy4iLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6dHJ1ZX1dLCJpZCI6InN0ZXAtYXBwcm92YWw6MDFNQTAwMDAwMDAwMDAwMDAwMDAwMDAyMDki" +
            "LCJraW5kIjoic3RlcC1hcHByb3ZhbCIsIm1hcmsiOiIiLCJwcm9qZWN0IjoiZXhhbXBsZS1vcHMiLCJxdWVzdGlvbiI6e30sInNpbmNlIjoiMj" +
            "AyNi0xMi0yNlQxMTo0NTowMFoiLCJ0aGluZyI6IjAxTUEwMDAwMDAwMDAwMDAwMDAwMDAwMjA5IiwidGl0bGUiOiJBZGQgYSByZXRlbnRpb24g" +
            "cG9saWN5IiwidiI6MX0",
            null,
        ),
        Sealed(
            "step-approval-long-body-without-peer-auth",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiX2V4YW1wbGVfZGlzcGF0Y2giLCJuYW1lIjoiY3gvOWYiLCJwcm9ncmFtIjoiIiwic2Vzc2lvbiI6IiJ9LC" +
            "JibG9ja3MiOnRydWUsImRlY2lzaW9ucyI6W3siYWxzbyI6IiIsIm5hbWUiOiJhcHByb3ZlIiwib3ZlciI6InRoZSB0YXNrJ3MgY29udGVudCBo" +
            "YXNoIiwicHJvb2YiOiJoYW5kcyIsInRha2VzIjpbImNvbmZpcm0iXX1dLCJldmlkZW5jZSI6W3siYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3" +
            "V0IjpmYWxzZSwibmFtZSI6InBsYW4iLCJzdW0iOiIiLCJ2YWx1ZSI6InN0b3JhZ2UiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0" +
            "ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6ImRlcGVuZHNfb24iLCJzdW0iOiIiLCJ2YWx1ZSI6IiIsInZhbHVlcyI6Wy" +
            "IwMU1BMDAwMDAwMDAwMDAwMDAwMDAwMDIwOSJdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwi" +
            "bmFtZSI6ImNvbnRlbnRfaGFzaCIsInN1bSI6IiIsInZhbHVlIjoic2hhMjU2OmYyMThmYmIxMzIwZDVhNjBlZTZhZTMwY2NmYzhlOWFmYjM1MT" +
            "JhOTJkMjA0NmFiYTY5MDNlN2E3Zjk2NWNmMTIiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwi" +
            "Y3V0Ijp0cnVlLCJuYW1lIjoiYm9keSIsInN1bSI6InNoYTI1NjowNTFhNjU2Nzk0OTliZjk5YTUxMTBkNjAwMjgxZWM1NGM5ZTUxNjg4N2I1OT" +
            "NiYzcxYTFkM2U5ZjA2YmY4ZDY0IiwidmFsdWUiOiJLZWVwIDMwIGRheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZWVwIDMwIGRh" +
            "eXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZWVwIDMwIGRheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZWVwIDMwIG" +
            "RheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZWVwIDMwIGRheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZWVwIDMw" +
            "IGRheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZWVwIDMwIGRheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZWVwID" +
            "MwIGRheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZWVwIDMwIGRheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZWVw" +
            "IDMwIGRheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZWVwIDMwIGRheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZW" +
            "VwIDMwIGRheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZWVwIDMwIGRheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBL" +
            "ZWVwIDMwIGRheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZWVwIDMwIGRheXMiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6dHJ1ZX1dLC" +
            "JpZCI6InN0ZXAtYXBwcm92YWw6MDFNQTAwMDAwMDAwMDAwMDAwMDAwMDAyMTAiLCJraW5kIjoic3RlcC1hcHByb3ZhbCIsIm1hcmsiOiIiLCJw" +
            "cm9qZWN0IjoiZXhhbXBsZS1vcHMiLCJxdWVzdGlvbiI6e30sInNpbmNlIjoiMjAyNi0xMi0yNlQxMTo0NjowMFoiLCJ0aGluZyI6IjAxTUEwMD" +
            "AwMDAwMDAwMDAwMDAwMDAwMjEwIiwidGl0bGUiOiJBcHBseSB0aGUgcmV0ZW50aW9uIHBvbGljeSIsInYiOjF9",
            null,
        ),
        Sealed(
            "proposals-without-peer-auth",
            "eyJhc2tlciI6eyJhY2NvdW50IjoiIiwibmFtZSI6IiIsInByb2dyYW0iOiIiLCJzZXNzaW9uIjoiIn0sImJsb2NrcyI6ZmFsc2UsImRlY2lzaW" +
            "9ucyI6W3siYWxzbyI6IiIsIm5hbWUiOiJhcHBseSIsIm92ZXIiOiIiLCJwcm9vZiI6ImhhbmRzIiwidGFrZXMiOltdfSx7ImFsc28iOiIiLCJu" +
            "YW1lIjoiZGlzbWlzcyIsIm92ZXIiOiIiLCJwcm9vZiI6ImhhbmRzIiwidGFrZXMiOltdfV0sImV2aWRlbmNlIjpbeyJhbHRlcmVkIjpmYWxzZS" +
            "wiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoiY291bnQiLCJzdW0iOiIiLCJ2YWx1ZSI6IjMiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9" +
            "XSwiaWQiOiJwcm9wb3NhbHM6cmV2aWV3Iiwia2luZCI6InByb3Bvc2FscyIsIm1hcmsiOiIiLCJwcm9qZWN0IjoiIiwicXVlc3Rpb24iOnt9LC" +
            "JzaW5jZSI6IiIsInRoaW5nIjoicmV2aWV3IiwidGl0bGUiOiIiLCJ2IjoxfQ",
            null,
        ),
    )

    val entries: List<String> = listOf(
        "eyJjcmVhdGVkIjoiMjAyNi0xMi0yNlQwMDoyMDowMFoiLCJpZCI6IjAxTUEwMDAwMDAwMDAwMDAwMDAwMDAwMzMxIiwia2luZCI6Im1lcmdlIi" +
            "wicGF5bG9hZCI6eyJkcm9wIjp7ImlkIjoiMDFNQTAwMDAwMDAwMDAwMDAwMDAwMDAzNTIiLCJuYW1lIjoiZGVwbG95LWZyZWV6ZS1vbGQifSwi" +
            "a2VlcCI6eyJpZCI6IjAxTUEwMDAwMDAwMDAwMDAwMDAwMDAwMzUxIiwibmFtZSI6ImRlcGxveS1mcmVlemUifSwia2V5IjoibWVyZ2U6YTpiIi" +
            "wib3V0c2lkZV90ZXh0Ijp0cnVlLCJzaW1pbGFyaXR5IjowLjkzfSwidiI6MX0",
        "eyJjcmVhdGVkIjoiMjAyNi0xMi0yNlQwMDoyMTowMFoiLCJpZCI6IjAxTUEwMDAwMDAwMDAwMDAwMDAwMDAwMzMyIiwia2luZCI6ImFyY2hpdm" +
            "UiLCJwYXlsb2FkIjp7ImRheXNfaWRsZSI6MTIwLCJpZCI6IjAxTUEwMDAwMDAwMDAwMDAwMDAwMDAwMzUzIiwia2V5IjoiYXJjaGl2ZTpjIiwi" +
            "bmFtZSI6Im9sZC1ob3N0IiwicmVhc29uIjoicXVvdGUgXCIgYmFja3NsYXNoIFxcIHNsYXNoIC8gPGI-Jlx0XG5cdTAwMDFcdTAwMWZ_IMOpIG" +
            "XMgSDigqwg8J-YgCDigKjigK5lZGlzcHXigKwuIn0sInYiOjF9",
        "eyJjcmVhdGVkIjoiMjAyNi0xMi0yNlQwMDoyMjowMFoiLCJpZCI6IjAxTUEwMDAwMDAwMDAwMDAwMDAwMDAwMzMzIiwia2luZCI6InN0YWxlX3" +
            "Rhc2siLCJwYXlsb2FkIjp7ImJ5IjpudWxsLCJjb21taXRzIjpbXSwia2V5Ijoic3RhbGU6ZCIsInRhc2siOiIwMU1BMDAwMDAwMDAwMDAwMDAw" +
            "MDAwMDM1NCIsInRpdGxlIjoiVHJ5IHRoZSBuZXcgY2FjaGUifSwidiI6MX0",
    )

    /** What the server alone knows of an item, as the vectors' messages state it. */
    val stated: Map<String, Map<String, String>> = mapOf(
        "access:01MA0000000000000000000101" to mapOf("challenge" to "UqYGCehe9RYMBLYi7z7yAQSITNL5tv9_dYaCKnHlJ-0"),
        "access:01MA0000000000000000000102" to mapOf("challenge" to "FvA2JvhSZuBb6ip6hKNqoaxXgF_nzFiLQargvnov24k"),
        "access:01MA0000000000000000000103" to mapOf("challenge" to "8h1n3HQHt7pxAH-CRbqJfxj1J0aiu090NaaUpIf2y9E"),
        "access:01MA0000000000000000000104" to mapOf("challenge" to "r_xTdNW5itb5BxW-AxS40s5VnJC7dKwBha5Q09c85Ds"),
        "access:01MA0000000000000000000105" to mapOf("challenge" to "0tEObv85TydbBMmJ-QJRWccnBrfOHoMbhvugJcqP5HI"),
        "access:01MA0000000000000000000106" to mapOf("challenge" to "bwtk0Rv6Ev_YMB7Oplc5SNWtSm9jW1ZVOQhA8bVt0vQ"),
        "access:01MA0000000000000000000107" to mapOf("challenge" to "D5w_LKyFbMSBKoo8Lq02NxWI6jHEQJSYJg_BqdVzepM"),
        "device-pairing:01MA0000000000000000000421" to mapOf("key" to "sha256:2bd1bb0c44a897c30a7aa0991cde38d8062fe441de50da0f46825344f602e827"),
        "device-pairing:01MA0000000000000000000422" to mapOf("key" to ""),
        "device-pairing:01MA0000000000000000000423" to mapOf("key" to "sha256:3a48153eedb59b4e0eb1c9d1961039aa1caea46c38685afd1cfbae81730047a3"),
    )

    const val DEVICE = "01MA0000000000000000000004"
    const val CREDENTIAL = "01MA0000000000000000000005"
    const val UNLOCK = "01MA0000000000000000000006"
    const val UNLOCK_CHALLENGE = "O_djJEQSQWJ4T6qqRHTbjCOxdT9b29tYRiI42v18JTE"
    const val TICKET = "v1.1798286700.aU-1HCl0UxyHc0eJ1arXfg"
    const val CHALLENGE = "yBcvVH9ReSnQplRXXULCKDZlhwjD6r5bTC7C2upxN78"
}
