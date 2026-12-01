---
title: Diagram Zoo
---

# Diagram Zoo

Test page: how different diagram sources render in Confluence.

## Mermaid (code blocks)

Flowchart:

```mermaid
flowchart LR
  A[Git push] --> B{CI}
  B -->|plan| C[Dry run]
  B -->|push| D[Update pages]
  D --> E((state.json))
```

Sequence:

```mermaid
sequenceDiagram
  participant Dev
  participant CI
  participant C as Confluence
  Dev->>CI: merge to main
  CI->>C: svod push
  C-->>CI: page ids
  CI-->>Dev: docs updated
```

Class:

```mermaid
classDiagram
  class Page {
    +string title
    +string pageId
    +render()
  }
  class Attachment
  Page "1" o-- "many" Attachment
```

Gantt:

```mermaid
gantt
  title Release plan
  dateFormat YYYY-MM-DD
  section v2
  Prune and move :done, 2026-11-20, 1d
  Serve :active, 2d
```

Pie:

```mermaid
pie showData
  title Pages by action
  "create" : 2
  "update" : 1
  "unchanged" : 3
```

ER:

```mermaid
erDiagram
  PAGE ||--o{ ATTACHMENT : has
  PAGE {
    string id
    string title
  }
```

## PlantUML (requires the Confluence PlantUML app)

Sequence:

```plantuml
@startuml
actor Dev
participant "svod" as M
database "Confluence" as C
Dev -> M: push
M -> C: REST v1 (create/update)
C --> M: page ids
M --> Dev: state.json
@enduml
```

Class:

```plantuml
@startuml
class Page {
  +title : string
  +pageId : string
  +render() : string
}
class Attachment {
  +name : string
  +sha256 : string
}
Page "1" o-- "*" Attachment
@enduml
```

Activity:

```plantuml
@startuml
start
:walk docs tree;
:diff vs state;
if (changes?) then (yes)
  :push pages;
else (no)
  :report ok;
endif
stop
@enduml
```

State:

```plantuml
@startuml
[*] --> Draft
Draft --> Reviewed: review
Reviewed --> Published: push
Published --> Draft: edit
@enduml
```

Component:

```plantuml
@startuml
package "svod" {
  [walk] --> [mapping]
  [mapping] --> [render]
  [render] --> [pusher]
}
cloud "Confluence DC" as C
[pusher] --> C : REST v1
@enduml
```

Mindmap (may need a recent PlantUML version):

```plantuml
@startmindmap
* svod
** sync
*** plan
*** push
** ui
*** serve
** export
*** dump
@endmindmap
```

Gantt:

```plantuml
@startgantt
projectscale daily
[Prototype] lasts 3 days
[Test] starts at [Prototype]'s end and lasts 2 days
@endgantt
```
