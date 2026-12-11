# Conversation Decrypted Transcript
- **Cascade/Conversation ID:** `22222222-2222-2222-2222-222222222222`
- **Total Steps:** 4
- **Generated on:** 2026-01-01 00:00:00

---

## Step 1: SEARCH_WEB (Status: CORTEX_STEP_STATUS_DONE)
*Timestamp: 2026-01-01 00:00:01 UTC*

### Web Search
- **Query:** `"fixture" query`
- **Provider:** `THIRD_PARTY_WEB_SEARCH_PROVIDER_GEMINI`

**Summary:**
```
fixture summary
second line
```

**Sources:**
1. [example.org](https://example.org/redirect/1)
2. [example.net](https://example.org/redirect/2)

---

## Step 2: SEARCH_WEB (Status: CORTEX_STEP_STATUS_DONE)
*Timestamp: 2026-01-01 00:00:02 UTC*

### Web Search
- **Query:** `fixture`
- **Domain:** `example.org`
- **Provider:** `THIRD_PARTY_WEB_SEARCH_PROVIDER_GEMINI`

**Summary:**
```
The domain has no page about it.
```

**Sources:** *(none stored)*

---

## Step 3: SEARCH_WEB (Status: CORTEX_STEP_STATUS_DONE)
*Timestamp: 2026-01-01 00:00:03 UTC*

### Web Search
- **Query:** `fixture query`
- **Provider:** `THIRD_PARTY_WEB_SEARCH_PROVIDER_GEMINI`

**Summary:**
```
fixture summary
```

**Sources:**
1. [First](https://example.org/1) (ID `1`)
2. [Second](https://example.org/2) (ID `2`)

---

## Step 4: SEARCH_WEB (Status: CORTEX_STEP_STATUS_ERROR)
*Timestamp: 2026-01-01 00:00:04 UTC*

### Web Search
- **Query:** `fixture`
- **Domain:** `example.org`

### Step Error
> [!WARNING]
> no summary returned from GenerateContent

---

