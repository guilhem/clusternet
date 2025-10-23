/*
Copyright 2024 The Clusternet Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package webhook

import (
	"context"
	"fmt"
	"reflect"
	"time"

	"github.com/dixudx/yacht"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/util/retry"
	"k8s.io/klog/v2"

	clusterapi "github.com/clusternet/clusternet/pkg/apis/clusters/v1beta1"
	clusternetClientSet "github.com/clusternet/clusternet/pkg/generated/clientset/versioned"
	informers "github.com/clusternet/clusternet/pkg/generated/informers/externalversions/clusters/v1beta1"
	listers "github.com/clusternet/clusternet/pkg/generated/listers/clusters/v1beta1"
	hubwebhook "github.com/clusternet/clusternet/pkg/hub/webhook"
)

// controllerKind contains the schema.GroupVersionKind for this controller type.
var controllerKind = clusterapi.SchemeGroupVersion.WithKind("ManagedValidatingWebhookConfiguration")

// HubController manages ManagedValidatingWebhookConfiguration resources on the hub side
type HubController struct {
	yachtController *yacht.Controller

	clusternetClient clusternetClientSet.Interface
	mvwcLister       listers.ManagedValidatingWebhookConfigurationLister
	mcLister         listers.ManagedClusterLister

	// webhookHandler is the handler for incoming webhook requests
	webhookHandler *hubwebhook.HubHandler
}

// NewHubController creates and initializes a new HubController
func NewHubController(
	clusternetClient clusternetClientSet.Interface,
	mvwcInformer informers.ManagedValidatingWebhookConfigurationInformer,
	mcInformer informers.ManagedClusterInformer,
	webhookHandler *hubwebhook.HubHandler,
) (*HubController, error) {
	c := &HubController{
		clusternetClient: clusternetClient,
		mvwcLister:       mvwcInformer.Lister(),
		mcLister:         mcInformer.Lister(),
		webhookHandler:   webhookHandler,
	}

	// create a yacht controller for managed-validating-webhook-configurations
	yachtController := yacht.NewController("hub-managed-validating-webhook-configurations").
		WithCacheSynced(
			mvwcInformer.Informer().HasSynced,
			mcInformer.Informer().HasSynced,
		).
		WithHandlerFunc(c.handle).
		WithEnqueueFilterFunc(func(oldObj, newObj interface{}) (bool, error) {
			// UPDATE: Decide whether discovery has reported a spec change.
			if oldObj != nil && newObj != nil {
				oldMvwc := oldObj.(*clusterapi.ManagedValidatingWebhookConfiguration)
				newMvwc := newObj.(*clusterapi.ManagedValidatingWebhookConfiguration)
				if newMvwc.DeletionTimestamp != nil {
					return true, nil
				}
				if reflect.DeepEqual(oldMvwc.Spec, newMvwc.Spec) &&
					reflect.DeepEqual(oldMvwc.Status, newMvwc.Status) {
					klog.V(4).Infof("no updates on ManagedValidatingWebhookConfiguration %s/%s, skipping syncing",
						oldMvwc.Namespace, oldMvwc.Name)
					return false, nil
				}
			}

			// ADD/DELETE/OTHER UPDATE
			return true, nil
		})

	// Manage the addition/update of ManagedValidatingWebhookConfiguration
	_, err := mvwcInformer.Informer().AddEventHandler(yachtController.DefaultResourceEventHandlerFuncs())
	if err != nil {
		return nil, err
	}

	c.yachtController = yachtController
	return c, nil
}

// Run starts the controller
func (c *HubController) Run(workers int, ctx context.Context) {
	c.yachtController.WithWorkers(workers).Run(ctx)
}

// handle processes a ManagedValidatingWebhookConfiguration
func (c *HubController) handle(obj interface{}) (requeueAfter *time.Duration, err error) {
	key := obj.(string)
	namespace, name, err := cache.SplitMetaNamespaceKey(key)
	if err != nil {
		utilruntime.HandleError(fmt.Errorf("invalid resource key: %s", key))
		return nil, nil
	}

	klog.V(4).Infof("start processing ManagedValidatingWebhookConfiguration %s", key)

	// Get the ManagedValidatingWebhookConfiguration resource
	mvwc, err := c.mvwcLister.ManagedValidatingWebhookConfigurations(namespace).Get(name)
	if errors.IsNotFound(err) {
		klog.V(2).Infof("ManagedValidatingWebhookConfiguration %s has been deleted", key)
		// TODO: Cleanup any resources created for this webhook configuration
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	if mvwc.DeletionTimestamp != nil {
		klog.Infof("ManagedValidatingWebhookConfiguration %s is being deleted", key)
		return nil, nil
	}

	// Update status
	if err := c.updateStatus(mvwc); err != nil {
		klog.Errorf("Failed to update status for ManagedValidatingWebhookConfiguration %s: %v", key, err)
		return nil, err
	}

	klog.Infof("Successfully synced ManagedValidatingWebhookConfiguration %s", key)
	return nil, nil
}

// updateStatus updates the status of a ManagedValidatingWebhookConfiguration
func (c *HubController) updateStatus(mvwc *clusterapi.ManagedValidatingWebhookConfiguration) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		// Get the latest version
		latest, err := c.clusternetClient.ClustersV1beta1().
			ManagedValidatingWebhookConfigurations(mvwc.Namespace).
			Get(context.TODO(), mvwc.Name, metav1.GetOptions{})
		if err != nil {
			return err
		}

		// Calculate webhook count
		webhookCount := int32(len(mvwc.Spec.Webhooks))

		// Since the resource is created in the dedicated namespace of a cluster,
		// it's implicitly scoped to that single cluster. Extract cluster name from namespace.
		// Namespace format is typically: clusternet-<cluster-id> or the cluster's dedicated namespace
		clusterNamespace := mvwc.Namespace

		// Update status
		now := metav1.Now()
		latest.Status.WebhookCount = webhookCount
		latest.Status.ActiveClusters = []string{clusterNamespace}
		latest.Status.LastSyncedTime = &now

		// Update conditions
		readyCondition := metav1.Condition{
			Type:               "Ready",
			Status:             metav1.ConditionTrue,
			LastTransitionTime: now,
			Reason:             "WebhooksConfigured",
			Message:            fmt.Sprintf("%d webhook(s) configured for cluster namespace %s", webhookCount, clusterNamespace),
		}

		// Update or add the Ready condition
		conditionUpdated := false
		for i := range latest.Status.Conditions {
			if latest.Status.Conditions[i].Type == "Ready" {
				latest.Status.Conditions[i] = readyCondition
				conditionUpdated = true
				break
			}
		}
		if !conditionUpdated {
			latest.Status.Conditions = append(latest.Status.Conditions, readyCondition)
		}

		// Update status
		_, err = c.clusternetClient.ClustersV1beta1().
			ManagedValidatingWebhookConfigurations(mvwc.Namespace).
			UpdateStatus(context.TODO(), latest, metav1.UpdateOptions{})
		return err
	})
}
