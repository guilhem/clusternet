# Architecture des Managed Validating Webhooks - Pattern Clusternet

## Question : Comment l'agent récupère la configuration ?

La fonctionnalité des Managed Validating Webhooks suit **le pattern standard de Clusternet** pour la synchronisation des configurations du hub vers les agents.

## Pattern Standard de Clusternet

### 1. **Namespace Dédié par Cluster**

Quand un cluster se connecte à Clusternet :

```
Agent (cluster enfant)                    Hub (cluster parent)
┌────────────────────────┐              ┌──────────────────────────────┐
│ ClusterID généré       │              │ Namespace créé automatiquement│
│ (via Lease UID)        │─────────────→│ clusternet-<cluster-id>      │
│ Ex: abc123-def456...   │              │                              │
└────────────────────────┘              └──────────────────────────────┘
```

### 2. **Kubeconfig Dédiée**

L'agent reçoit une kubeconfig spéciale pour accéder **uniquement** à son namespace dédié dans le hub :

```go
// Dans pkg/agent/agent.go
func (agent *Agent) registerSelfCluster(ctx context.Context) {
    // 1. Récupère le ClusterID depuis le Lease
    clusterID, err := agent.getClusterID(ctx, agent.childKubeClientSet)
    
    // 2. Enregistre le cluster auprès du hub
    agent.bootstrapClusterRegistrationIfNeeded(ctx)
    
    // 3. Reçoit une kubeconfig dédiée avec accès limité
    agent.parentDedicatedKubeConfig = // kubeconfig du hub
    agent.DedicatedNamespace = // namespace dédié (ex: "clusternet-abc123")
}
```

### 3. **InformerFactory Scopé au Namespace Dédié**

L'agent crée des informers qui watchent **uniquement** les ressources dans son namespace dédié :

```go
// Dans pkg/agent/deployer/deployer.go
func (d *Deployer) Run(ctx context.Context, ...) error {
    // Informer factory limité au namespace dédié
    clusternetInformerFactory := informers.NewSharedInformerFactoryWithOptions(
        clusternetclient,
        known.DefaultResync,
        informers.WithNamespace(*dedicatedNamespace), // ← IMPORTANT !
    )
    
    // Watch des ressources dans le namespace dédié
    clusternetInformerFactory.Apps().V1alpha1().HelmReleases().Informer()
    clusternetInformerFactory.Apps().V1alpha1().Descriptions().Informer()
    clusternetInformerFactory.Start(ctx.Done())
}
```

### 4. **Les Ressources sont Scopées au Namespace**

Les administrateurs créent des ressources dans le namespace dédié du cluster :

```yaml
# Créé dans le hub, dans le namespace clusternet-abc123
apiVersion: apps.clusternet.io/v1alpha1
kind: HelmRelease
metadata:
  name: my-app
  namespace: clusternet-abc123  # ← Namespace dédié du cluster
spec:
  # ...
```

L'agent détecte automatiquement cette ressource via son informer !

## Application aux Managed Validating Webhooks

### Architecture Corrigée

```
Hub (Parent Cluster)                    Agent (Child Cluster)
┌──────────────────────────────┐      ┌─────────────────────────────┐
│ Namespace: clusternet-abc123 │      │ ClusterID: abc123-def456... │
│                               │      │                             │
│ ManagedValidatingWebhook      │      │ ┌─────────────────────┐   │
│ Configuration                 │      │ │ Webhook Controller  │   │
│ metadata:                     │      │ │  (avec Informer)    │   │
│   name: my-webhook            │      │ └─────────┬───────────┘   │
│   namespace: clusternet-abc123│◄─────┼───────────┘               │
│ spec:                         │watch │                             │
│   webhooks:                   │      │ ┌─────────────────────┐   │
│   - name: validate-pods       │      │ │  Webhook Server     │   │
│     rules: [...]              │      │ │  :6443              │   │
│                               │      │ └─────────────────────┘   │
└──────────────────────────────┘      └─────────────────────────────┘
```

### Création de la Configuration (par l'admin)

```bash
# 1. Trouver le namespace dédié du cluster
kubectl get managedclusters
# NAME            CLUSTER ID              SYNC MODE   KUBERNETES   STATUS
# cluster-tokyo   abc123-def456-...       Pull        v1.28.0      Ready

# 2. Créer la configuration webhook dans le namespace dédié
kubectl apply -f - <<EOF
apiVersion: clusters.clusternet.io/v1beta1
kind: ManagedValidatingWebhookConfiguration
metadata:
  name: production-webhooks
  namespace: clusternet-abc123-def456  # ← Namespace dédié !
spec:
  webhooks:
  - name: validate-pods
    rules:
    - operations: ["CREATE", "UPDATE"]
      apiGroups: [""]
      apiVersions: ["v1"]
      resources: ["pods"]
    failurePolicy: Fail
    sideEffects: None
    admissionReviewVersions: ["v1"]
EOF
```

### L'Agent Détecte Automatiquement

```go
// Dans pkg/agent/webhook/controller.go - Simplifié maintenant !
func NewController(
    clusternetClient clusternetClientSet.Interface,
    mvwcInformer informers.ManagedValidatingWebhookConfigurationInformer, // ← Scopé au namespace dédié
    webhookServer *Server,
) (*Controller, error) {
    // Pas besoin de clusterSelector !
    // L'informer ne voit que les ressources du namespace dédié de ce cluster
    
    c := &Controller{
        clusternetClient: clusternetClient,
        mvwcLister:       mvwcInformer.Lister(),
        webhookServer:    webhookServer,
    }
    // ...
}
```

## Intégration dans l'Agent

```go
// Dans pkg/agent/agent.go (à ajouter)
func (agent *Agent) run(ctx context.Context) {
    agent.registerSelfCluster(ctx)
    
    // ... code existant ...
    
    // Créer l'informer factory pour le namespace dédié
    parentClusternetClient := clusternetclientset.NewForConfigOrDie(agent.parentDedicatedKubeConfig)
    parentClusternetInformerFactory := clusternetinformers.NewSharedInformerFactoryWithOptions(
        parentClusternetClient,
        known.DefaultResync,
        clusternetinformers.WithNamespace(*agent.DedicatedNamespace), // ← Scopé !
    )
    
    // Créer le serveur webhook
    webhookServer := webhook.NewServer(
        agent.agentOptions.WebhookServerPort,
        *agent.ClusterID,
        *agent.DedicatedNamespace,
        parentClusternetClient,
    )
    go webhookServer.Start(ctx, certFile, keyFile)
    
    // Créer le contrôleur webhook
    webhookController, err := webhook.NewController(
        parentClusternetClient,
        parentClusternetInformerFactory.Clusters().V1beta1().ManagedValidatingWebhookConfigurations(),
        webhookServer,
    )
    go webhookController.Run(2, ctx)
    
    parentClusternetInformerFactory.Start(ctx.Done())
}
```

## Comparaison : Avant vs Après

### ❌ AVANT (Incorrect - Pas le pattern Clusternet)

```yaml
# Ressource cluster-scoped dans le hub
apiVersion: clusters.clusternet.io/v1beta1
kind: ManagedValidatingWebhookConfiguration
metadata:
  name: my-webhook
  # PAS de namespace
spec:
  clusterSelector:  # ← Nécessaire mais pas le pattern Clusternet
    matchLabels:
      environment: production
  webhooks: [...]
```

**Problèmes :**
- L'agent n'a pas accès aux ressources cluster-scoped du hub
- Nécessite un clusterSelector et une logique de matching complexe
- Ne suit pas le pattern standard de Clusternet

### ✅ APRÈS (Correct - Pattern Clusternet Standard)

```yaml
# Ressource namespace-scoped dans le namespace dédié
apiVersion: clusters.clusternet.io/v1beta1
kind: ManagedValidatingWebhookConfiguration
metadata:
  name: my-webhook
  namespace: clusternet-abc123  # ← Namespace dédié du cluster
spec:
  # PAS de clusterSelector ! Implicitement scopé au cluster
  webhooks: [...]
```

**Avantages :**
- ✅ L'agent a accès via sa kubeconfig dédiée
- ✅ Pas besoin de clusterSelector (implicite via le namespace)
- ✅ Suit le pattern standard de Clusternet
- ✅ Sécurité : isolation par namespace
- ✅ Simple : un webhook par cluster managé

## Flux Complet

```
1. Admin crée ManagedValidatingWebhookConfiguration dans clusternet-abc123

2. Informer de l'agent (scopé au namespace dédié) détecte la ressource
   
3. Contrôleur webhook de l'agent enregistre les webhooks dans le serveur local

4. Kubernetes API Server du cluster managé appelle le webhook

5. Serveur webhook de l'agent forward au hub

6. Hub valide et répond

7. Agent retourne la réponse au Kubernetes API Server
```

## Avantages de ce Pattern

1. **Sécurité** : Chaque agent ne peut accéder qu'à son propre namespace
2. **Simplicité** : Pas besoin de logique de sélection de clusters
3. **Cohérence** : Même pattern que toutes les autres ressources Clusternet
4. **Scalabilité** : Isolation naturelle entre clusters
5. **Standard** : Facile à comprendre pour qui connaît Clusternet

## Exemple Complet

```bash
# 1. L'agent se connecte et son cluster est enregistré
kubectl get managedclusters
# NAME     CLUSTER ID    SYNC MODE   KUBERNETES   STATUS
# tokyo    abc-123...    Pull        v1.28.0      Ready

# 2. Clusternet crée automatiquement le namespace clusternet-abc-123

# 3. Admin crée un webhook pour ce cluster spécifique
kubectl apply -f - <<EOF
apiVersion: clusters.clusternet.io/v1beta1
kind: ManagedValidatingWebhookConfiguration
metadata:
  name: security-validation
  namespace: clusternet-abc-123  # ← Pour le cluster tokyo seulement
spec:
  webhooks:
  - name: validate-security-context
    rules:
    - operations: ["CREATE"]
      apiGroups: [""]
      apiVersions: ["v1"]
      resources: ["pods"]
    failurePolicy: Fail
EOF

# 4. L'agent tokyo détecte automatiquement cette configuration
#    et configure son serveur webhook local

# 5. Dans le cluster tokyo, essayez de créer un pod
#    Le webhook intercepte et valide via le hub !
```

C'est beaucoup plus élégant et suit parfaitement le pattern Clusternet ! 🎯
