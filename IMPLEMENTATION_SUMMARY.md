# Implémentation des Managed Validating Webhooks pour Clusternet

## Résumé

Cette implémentation ajoute une fonctionnalité permettant d'exposer des webhooks de validation Kubernetes depuis les clusters managés vers le hub Clusternet, inversant le sens habituel de communication.

## Fichiers créés

### 1. API / CRD

- **`pkg/apis/clusters/v1beta1/webhook_types.go`**
  - Définit la ressource `ManagedValidatingWebhookConfiguration`
  - Spec: clusterSelector, webhooks[], webhookServerPort
  - Status: webhookCount, activeClusters, lastSyncedTime, conditions
  - Génère automatiquement: deepcopy, client, lister, informer

- **`pkg/apis/clusters/v1beta1/register.go`** (modifié)
  - Enregistre les nouveaux types dans le scheme

- **`manifests/crds/clusters.clusternet.io_managedvalidatingwebhookconfigurations.yaml`** (généré)
  - CRD Kubernetes prêt à déployer
  - Validation kubebuilder
  - Short name: `mvwc`

### 2. Agent Components

- **`pkg/agent/webhook/server.go`**
  - Serveur HTTP/HTTPS qui écoute sur un port configurable
  - Endpoints:
    - `/validate/<webhook-name>` - Reçoit les AdmissionReview
    - `/healthz` - Health check
    - `/readyz` - Readiness check
  - Forward les requêtes au hub via le client Kubernetes parent
  - Gestion des timeouts et erreurs

- **`pkg/agent/webhook/controller.go`**
  - Contrôleur Yacht qui surveille les ManagedValidatingWebhookConfiguration
  - Enregistre/désenregistre les webhooks dans le serveur
  - Vérifie le clusterSelector pour filtrer les webhooks applicables
  - Gère le cycle de vie des webhooks

### 3. Hub Components

- **`pkg/hub/webhook/handler.go`**
  - Handler HTTP pour recevoir les requêtes forwarded
  - Route: `/webhooks/<namespace>/<webhook-name>`
  - Support des validateurs personnalisés (ValidatorFunc)
  - Validation par défaut si aucun validateur enregistré
  - Parse et répond aux AdmissionReview v1

- **`pkg/controllers/clusters/webhook/webhook_controller.go`**
  - Contrôleur hub qui gère le status des webhooks
  - Met à jour webhookCount et activeClusters
  - Maintient les conditions Ready
  - Trouve les clusters correspondants au selector

### 4. Documentation & Exemples

- **`docs/managed-validating-webhooks.md`**
  - Documentation complète de la fonctionnalité
  - Architecture et flux de données
  - Guide d'utilisation
  - Configuration agent et hub
  - Cas d'usage et limitations

- **`examples/managed-webhook/webhook-examples.yaml`**
  - 3 exemples de ManagedValidatingWebhookConfiguration
  - Validation de Pods avec sélecteur de cluster
  - Validation de Namespaces (tous clusters)
  - Validation de ressources de sécurité avec règles multiples

- **`examples/managed-webhook/custom-validator.go`**
  - Exemples de validateurs personnalisés en Go
  - ValidatePodResourceLimits - Vérifie les limites de ressources
  - ValidateNamespaceLabels - Vérifie les labels requis
  - ValidateDeploymentReplicas - Valide le nombre de replicas
  - Fonction RegisterCustomValidators pour intégration

## Architecture

```
Hub (Parent Cluster)
├── CRD: ManagedValidatingWebhookConfiguration
├── Controller: webhook_controller.go
│   └── Met à jour le status (activeClusters, webhookCount)
└── Handler: handler.go
    ├── Reçoit les AdmissionReview forwarded
    ├── Exécute les ValidatorFunc enregistrés
    └── Retourne AdmissionResponse

Agent (Child Cluster)
├── Server: server.go
│   ├── Écoute sur port configurable (défaut: 6443)
│   ├── Reçoit AdmissionReview du K8s API Server
│   └── Forward au hub via REST client
└── Controller: controller.go
    ├── Surveille ManagedValidatingWebhookConfiguration
    ├── Filtre par clusterSelector
    └── Enregistre webhooks dans le serveur
```

## Flux de données

1. Admin crée `ManagedValidatingWebhookConfiguration` dans le hub
2. Hub controller met à jour le status
3. Agent controller détecte la ressource (si clusterSelector match)
4. Agent enregistre les webhooks dans son serveur local
5. K8s API Server du cluster managé appelle le webhook
6. Agent server reçoit l'AdmissionReview
7. Agent forward la requête au hub
8. Hub handler valide (validateur custom ou par défaut)
9. Hub retourne AdmissionResponse
10. Agent retourne la réponse au K8s API Server

## Intégration requise

### Dans l'agent (pkg/agent/agent.go)

```go
// Créer le serveur webhook
webhookServer := webhook.NewServer(
    webhookPort,
    *clusterID,
    *dedicatedNamespace,
    parentDedicatedKubeConfig,
)

// Démarrer le serveur
go func() {
    if err := webhookServer.Start(ctx, certFile, keyFile); err != nil {
        klog.Fatalf("Failed to start webhook server: %v", err)
    }
}()

// Créer le contrôleur webhook
webhookController, err := webhook.NewController(
    clusternetClient,
    clusternetInformerFactory.Clusters().V1beta1().ManagedValidatingWebhookConfigurations(),
    clusternetInformerFactory.Clusters().V1beta1().ManagedClusters(),
    webhookServer,
    clusterLabels,
)

// Démarrer le contrôleur
go webhookController.Run(2, ctx)
```

### Dans le hub (pkg/hub/hub.go)

```go
// Créer le handler webhook
webhookHandler := hubwebhook.NewHubHandler(clusternetClient)

// Enregistrer les validateurs personnalisés (optionnel)
webhookHandler.RegisterValidator("my-webhook", myValidatorFunc)

// Installer les routes (ajouter au mux existant)
webhookHandler.InstallRoutes(mux)

// Créer le contrôleur
webhookController, err := webhook.NewHubController(
    clusternetClient,
    clusternetInformerFactory.Clusters().V1beta1().ManagedValidatingWebhookConfigurations(),
    clusternetInformerFactory.Clusters().V1beta1().ManagedClusters(),
    webhookHandler,
)

// Démarrer le contrôleur
go webhookController.Run(2, ctx)
```

## Tests suggérés

1. **Test unitaire du serveur webhook**
   - Vérifier le parsing des AdmissionReview
   - Tester l'enregistrement/désenregistrement
   - Mock du forward au hub

2. **Test unitaire des contrôleurs**
   - Vérifier le matching du clusterSelector
   - Test du cycle de vie (add/update/delete)
   - Mock des informers

3. **Test d'intégration**
   - Déployer un cluster managé avec l'agent
   - Créer une ManagedValidatingWebhookConfiguration
   - Créer un Pod qui devrait être rejeté
   - Vérifier que le webhook est appelé et rejette

4. **Test de performance**
   - Mesurer la latence du forward
   - Test sous charge (nombreuses requêtes webhook)
   - Vérifier les timeouts

## Sécurité

- ✅ Communication hub-agent via websocket sécurisé existant
- ⚠️ TODO: TLS pour le serveur webhook de l'agent
- ⚠️ TODO: Authentification des requêtes webhook
- ⚠️ TODO: RBAC pour créer/modifier les ManagedValidatingWebhookConfiguration

## Prochaines étapes

1. **Intégration dans agent.go et hub.go** ✅ Code prêt, à intégrer
2. **Génération des certificats TLS** - Pour le serveur webhook agent
3. **Tests** - Unitaires et d'intégration
4. **MutatingWebhooks** - Extension future pour supporter les mutations
5. **Métriques** - Prometheus metrics pour le monitoring
6. **Interface CLI** - kubectl plugin pour gérer les webhooks

## Commandes utiles

```bash
# Générer les CRDs et le code
make generated

# Déployer le CRD
kubectl apply -f manifests/crds/clusters.clusternet.io_managedvalidatingwebhookconfigurations.yaml

# Créer un webhook
kubectl apply -f examples/managed-webhook/webhook-examples.yaml

# Lister les webhooks
kubectl get mvwc -A

# Voir le status d'un webhook
kubectl describe mvwc validate-production-pods -n clusternet-system

# Vérifier les logs de l'agent
kubectl logs -n clusternet-system clusternet-agent-xxx -f

# Vérifier les logs du hub
kubectl logs -n clusternet-system clusternet-hub-xxx -f
```

## Conformité avec les conventions du projet

✅ **Structure des APIs**: Suit le pattern existant dans `pkg/apis/clusters/v1beta1/`
✅ **Contrôleurs**: Utilise Yacht controller comme les autres contrôleurs
✅ **Génération de code**: Compatible avec `make generated`
✅ **Documentation**: Suit le format des docs existantes
✅ **Exemples**: Structure similaire aux exemples existants
✅ **Licence**: Headers Apache 2.0 sur tous les fichiers
✅ **Imports**: Utilise les mêmes dépendances que le projet
✅ **Naming**: Conventions Go et Kubernetes respectées

## Notes importantes

- Le serveur webhook de l'agent doit être accessible depuis le Kubernetes API server du cluster managé
- Le port par défaut est 6443 mais peut être configuré
- La communication agent→hub utilise l'infrastructure websocket existante
- Les validateurs personnalisés sont optionnels, un validateur par défaut est fourni
- Le clusterSelector permet de cibler des clusters spécifiques
- Multiple webhooks peuvent être définis dans une seule configuration
