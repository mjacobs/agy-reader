# Conversation Decrypted Transcript
- **Cascade/Conversation ID:** `22222222-2222-2222-2222-222222222222`
- **Total Steps:** 5
- **Generated on:** 2026-01-01 00:00:00

---

## Step 1: SEARCH_WEB (Status: CORTEX_STEP_STATUS_DONE)
*Timestamp: 2026-01-01 00:00:01 UTC*

### Web Search
- **Search Type:** `SEARCH_WEB_TYPE_IMAGE`
- **Search URL:** [https://example.org/search?q=first+line](https://example.org/search?q=first+line)

**Query:**
```
first line
second line
```

**Summary:**
````
### A heading
> [!WARNING]
```
not a fence of the transcript
```
- [a link](https://example.net)
````

**Sources:**
1. [A \[bracketed\] \*title\*](https://example.org/a_%28b%29)
2. `Not a web link`: `javascript:alert(1)` (ID `doc-2`)
3. `https://example.org/has space` (ID `doc-3`)
4. `Stored without a URL` (ID `doc-4`)
5. *(no title or URL stored)* (ID `doc-5`)
6. `Entity-like address`: `https://example.org/?a=1&copy;=2`

---

## Step 2: SEARCH_WEB (Status: CORTEX_STEP_STATUS_DONE)
*Timestamp: 2026-01-01 00:00:02 UTC*

### Web Search
- **Query:** `fields this reader does not know`
- **Provider:** `THIRD_PARTY_WEB_SEARCH_PROVIDER_GEMINI`

**Summary:**
```
A summary.
```

**Sources:**
1. [First](https://example.org/1) (ID `1`)
2. [Second](https://example.org/2) (ID `2`)

**Other stored search fields (not shown above):**
```json
{
  "futureField": {
    "kept": true
  },
  "thirdPartyConfig": {
    "model": "FUTURE_MODEL"
  },
  "webDocuments": [
    {
      "summary": "Stored per source",
      "timestamp": "2026-01-01T00:00:00Z"
    },
    {
      "media": {
        "inlineData": "embedded, not shown (4 base64 characters)"
      }
    }
  ]
}
```

---

## Step 3: SEARCH_WEB (Status: CORTEX_STEP_STATUS_DONE)
*Timestamp: 2026-01-01 00:00:03 UTC*

### Web Search
*(The stored search is not in a shape this reader understands; it is shown as stored.)*

```json
{
  "query": 5,
  "summary": "The query is not text, so no field of this payload can be trusted."
}
```

---

## Step 4: SEARCH_WEB (Status: CORTEX_STEP_STATUS_DONE)
*Timestamp: 2026-01-01 00:00:04 UTC*

*(No additional details stored for this step type)*

---

## Step 5: SEARCH_WEB (Status: CORTEX_STEP_STATUS_DONE)
*Timestamp: 2026-01-01 00:00:05 UTC*

*(No additional details stored for this step type)*

---

