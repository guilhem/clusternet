# Managed Validating Webhooks

## Vue d'ensemble

Cette fonctionnalité permet d'exposer des webhooks de validation Kubernetes depuis les clusters managés (agents) vers le hub Clusternet. Au lieu que le hub accède aux clusters, ce sont les clusters qui exposent un serveur webhook local qui transmet les requêtes au hub pour validation.

## Architecture

```
┌─────────────────────┐
│  Managed Cluster    │
│  (with Agent)       │
│                     │
│  ┌──────────────┐   │      ┌─────────────────┐
│  │ Kubernetes   │   │      │  Clusternet Hub │
│  │ API Server   │   │      │                 │
│  └──────┬───────┘   │      │  ┌───────────┐  │
│         │           │      │  │  Webhook  │  │
│         │ webhook   │      │  │  Handler  │  │
│         │           │      │  └─────▲─────┘  │
│         ▼           │      │        │        │
│  ┌──────────────┐   │      │        │        │
│  │   Webhook    │   │  ws  │        │        │
│  │   Server     ├───┼──────┼────────┘        │
│  │  (on Agent)  │◄──┼──────┤                 │
│  └──────────────┘   │      │                 │
│                     │      │                 │
└─────────────────────┘      └─────────────────┘
```

### Flux de données

1. Le hub crée une ressource `ManagedValidatingWebhookConfiguration`
2. L'agent détecte cette ressource et démarre un serveur webhook local
3. Un `ValidatingWebhookConfiguration` Kubernetes standard est créé dans le cluster managé
4. Quand le Kubernetes API server appelle le webhook, il contacte le serveur local de l'agent
5. L'agent forward la requête au hub via la connexion websocket existante
6. Le hub valide la requête et renvoie une réponse
7. L'agent retourne la réponse au Kubernetes API server

## Utilisation

### 1. Créer une ManagedValidatingWebhookConfiguration

```yaml
apiVersion: clusters.clusternet.io/v1beta1
kind: ManagedValidatingWebhookConfiguration
metadata:
  name: example-webhook
  namespace: clusternet-<cluster-id>
spec:
  # Sélecteur de clusters (optionnel, vide = tous les clusters)
  clusterSelector:
    matchLabels:
      environment: production
  
  # Port du serveur webhook sur l'agent (défaut: 6443)
  webhookServerPort: 6443
  
  # Liste des webhooks
  webhooks:
  - name: validate-pods
    rules:
    - operations: ["CREATE", "UPDATE"]
      apiGroups: [""]
      apiVersions: ["v1"]
      resources: ["pods"]
    failurePolicy: Fail
    sideEffects: None
    admissionReviewVersions: ["v1", "v1beta1"]
    timeoutSeconds: 10
```

### 2. Le webhook est automatiquement configuré

Une fois créée, la ressource est automatiquement:
- Détectée par l'agent du cluster correspondant
- Configurée dans le serveur webhook de l'agent
- Prête à recevoir des requêtes du Kubernetes API server

### 3. Implémenter la validation côté hub

Les validateurs personnalisés peuvent être enregistrés dans le hub:

```go
// Dans le code du hub
webhookHandler.RegisterValidator("validate-pods", func(ctx context.Context, req *admissionv1.AdmissionRequest) (*admissionv1.AdmissionResponse, error) {
    // Votre logique de validation ici
    
    if /* validation échoue */ {
        return &admissionv1.AdmissionResponse{
            UID:     req.UID,
            Allowed: false,
            Result: &metav1.Status{
                Message: "Validation failed: ...",
            },
        }, nil
    }
    
    return &admissionv1.AdmissionResponse{
        UID:     req.UID,
        Allowed: true,
    }, nil
})
```

## Composants

### CRD: ManagedValidatingWebhookConfiguration

Défini dans `pkg/apis/clusters/v1beta1/webhook_types.go`

**Spec:**
- `clusterSelector`: Sélecteur de labels pour choisir les clusters cibles
- `webhooks`: Liste des webhooks à exposer
- `webhookServerPort`: Port d'écoute du serveur webhook

**Status:**
- `webhookCount`: Nombre de webhooks configurés
- `activeClusters`: Liste des clusters où le webhook est actif
- `lastSyncedTime`: Dernière synchronisation
- `conditions`: État du webhook

### Agent: Serveur Webhook

`pkg/agent/webhook/server.go`

- Écoute sur un port configurable (défaut: 6443)
- Reçoit les requêtes d'admission du Kubernetes API server
- Forward les requêtes au hub via websocket
- Endpoints:
  - `/validate/<webhook-name>`: Endpoint de validation
  - `/healthz`: Health check
  - `/readyz`: Readiness check

### Agent: Contrôleur

`pkg/agent/webhook/controller.go`

- Surveille les `ManagedValidatingWebhookConfiguration`
- Configure le serveur webhook en fonction des ressources
- Gère l'enregistrement/désenregistrement des webhooks

### Hub: Handler

`pkg/hub/webhook/handler.go`

- Reçoit les requêtes forwarded par les agents
- Exécute la logique de validation
- Supporte l'enregistrement de validateurs personnalisés
- Endpoint: `/webhooks/<namespace>/<webhook-name>`

### Hub: Contrôleur

`pkg/controllers/clusters/webhook/webhook_controller.go`

- Gère les `ManagedValidatingWebhookConfiguration` côté hub
- Met à jour le status avec la liste des clusters actifs
- Maintient les conditions de ready

## Configuration

### Configuration de l'agent

L'agent doit être configuré avec:

```go
// Créer le serveur webhook
webhookServer := webhook.NewServer(
    webhookPort,          // Port (défaut: 6443)
    clusterID,            // ID unique du cluster
    dedicatedNamespace,   // Namespace dédié dans le hub
    parentClient,         // Client Kubernetes vers le hub
)

// Démarrer le serveur
go webhookServer.Start(ctx, certFile, keyFile)

// Créer le contrôleur webhook
webhookController := webhook.NewController(
    clusternetClient,
    mvwcInformer,
    mcInformer,
    webhookServer,
    clusterLabels,
)

// Démarrer le contrôleur
go webhookController.Run(workers, ctx)
```

### Configuration du hub

Le hub doit être configuré avec:

```go
// Créer le handler webhook
webhookHandler := hubwebhook.NewHubHandler(clusternetClient)

// Installer les routes
webhookHandler.InstallRoutes(mux)

// Créer le contrôleur
webhookController := webhook.NewHubController(
    clusternetClient,
    mvwcInformer,
    mcInformer,
    webhookHandler,
)

// Démarrer le contrôleur
go webhookController.Run(workers, ctx)
```

## Sécurité

### TLS

Le serveur webhook de l'agent devrait utiliser TLS pour sécuriser la communication avec le Kubernetes API server:

- Générer des certificats TLS pour le serveur webhook
- Configurer le serveur avec `certFile` et `keyFile`
- Le certificat doit être signé par une CA reconnue par le cluster

### Communication Hub-Agent

La communication entre l'agent et le hub utilise l'infrastructure websocket existante de Clusternet, qui est déjà sécurisée.

## Cas d'usage

1. **Validation centralisée**: Appliquer des politiques de validation depuis le hub à plusieurs clusters
2. **Conformité**: Garantir que les ressources respectent les standards de l'organisation
3. **Sécurité**: Bloquer la création de ressources non conformes aux politiques de sécurité
4. **Audit**: Logger toutes les tentatives de création/modification de ressources sensibles

## Limitations

- Les webhooks ne supportent que les opérations de validation (pas de mutation)
- Le timeout des requêtes est limité par Kubernetes (max 30 secondes)
- La latence de la connexion websocket peut affecter les performances
- Nécessite que l'agent puisse accepter des connexions entrantes sur le port webhook

## Développement futur

- Support des MutatingWebhooks
- Métriques et monitoring des webhooks
- Mise en cache des validations pour améliorer les performances
- Support de validateurs basés sur des règles déclaratives (CEL, Rego, etc.)
- Interface web pour gérer les webhooks
